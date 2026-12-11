package http

import (
	"context"
	"io"
	"log/slog"
	"maps"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/adamantal/prmoji/internal/config"
	"github.com/adamantal/prmoji/internal/store"
	"github.com/adamantal/prmoji/internal/util"
)

// fakeReactor tracks the reactions present on Slack. If block is set, the first add
// signals entered and waits on block.
type fakeReactor struct {
	mu      sync.Mutex
	present map[string]bool
	entered chan struct{}
	block   chan struct{}
}

func (f *fakeReactor) AddReaction(_ context.Context, _, _, emoji string) error {
	if f.block != nil {
		f.entered <- struct{}{}
		<-f.block
		f.block = nil
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.present[emoji] = true
	return nil
}

func (f *fakeReactor) RemoveReaction(_ context.Context, _, _, emoji string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.present, emoji)
	return nil
}

func (f *fakeReactor) emoji() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Sorted(maps.Keys(f.present))
}

const (
	prURL  = "https://github.com/acme/web/pull/42"
	prURL2 = "https://github.com/acme/web/pull/43"
)

type ghEvent struct{ typ, body string }

func review(pr, action, state, reviewer string) ghEvent {
	return ghEvent{"pull_request_review", `{"action":"` + action + `","review":{"state":"` + state + `","user":{"login":"` + reviewer + `"}},` +
		`"pull_request":{"html_url":"` + pr + `","user":{"login":"author"}}}`}
}

func prEvent(action string, merged bool) ghEvent {
	m := "false"
	if merged {
		m = "true"
	}
	return ghEvent{"pull_request", `{"action":"` + action + `","pull_request":{"merged":` + m + `,"html_url":"` + prURL + `"}}`}
}

func slackMessage(text string) []byte {
	return []byte(`{"event":{"text":"` + text + `","channel":"C1","event_ts":"1.2"}}`)
}

func newBackfillHandlers(t *testing.T, r *fakeReactor) *Handlers {
	t.Helper()
	st, err := store.NewSQLiteStore(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return &Handlers{
		Cfg:   config.Config{EmojiPools: util.DefaultEmojiPools(), SuppressAuthorComments: true},
		Store: st,
		Slack: r,
		Log:   slog.New(slog.NewTextHandler(io.Discard, nil)),
	}
}

func TestBackfillOnIngest(t *testing.T) {
	approved := review(prURL, "submitted", "approved", "rev")
	tests := []struct {
		name    string
		events  []ghEvent
		message string
		want    []string
	}{
		{"no earlier events", nil, "<" + prURL + ">", nil},
		{"approved", []ghEvent{approved}, "<" + prURL + ">", []string{"white_check_mark"}},
		{"approved and merged", []ghEvent{approved, prEvent("closed", true)}, "<" + prURL + ">", []string{"pr-merged", "white_check_mark"}},
		{"approval dismissed", []ghEvent{approved, review(prURL, "dismissed", "dismissed", "rev")}, "<" + prURL + ">", nil},
		{"author self-comment is not recorded", []ghEvent{review(prURL, "submitted", "commented", "author")}, "<" + prURL + ">", nil},
		{"copilot comment", []ghEvent{review(prURL, "submitted", "commented", "copilot-pull-request-reviewer[bot]")}, "<" + prURL + ">", []string{"robot_face"}},
		{"closed", []ghEvent{prEvent("closed", false)}, "<" + prURL + ">", []string{"wastebasket"}},
		{"closed then reopened", []ghEvent{prEvent("closed", false), prEvent("reopened", false)}, "<" + prURL + ">", nil},
		{"second PR uses slot 1", []ghEvent{review(prURL2, "submitted", "approved", "rev")}, "<" + prURL + "> and <" + prURL2 + ">", []string{"heavy_check_mark"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := &fakeReactor{present: map[string]bool{}}
			h := newBackfillHandlers(t, r)
			for _, e := range tt.events {
				h.processGitHubEvent(e.typ, []byte(e.body))
			}
			if got := r.emoji(); len(got) != 0 {
				t.Fatalf("reacted before any message: %v", got)
			}

			h.processSlackEvent(slackMessage(tt.message))
			if got := r.emoji(); !slices.Equal(got, tt.want) {
				t.Fatalf("reactions = %v, want %v", got, tt.want)
			}
		})
	}
}

// A dismissal that arrives while the backfill adds the approval must still remove it.
func TestBackfill_dismissalDuringBackfill(t *testing.T) {
	r := &fakeReactor{present: map[string]bool{}}
	h := newBackfillHandlers(t, r)
	approved := review(prURL, "submitted", "approved", "rev")
	h.processGitHubEvent(approved.typ, []byte(approved.body))

	r.entered, r.block = make(chan struct{}), make(chan struct{})
	var wg sync.WaitGroup
	wg.Go(func() { h.processSlackEvent(slackMessage("<" + prURL + ">")) })
	<-r.entered

	dismissed := review(prURL, "dismissed", "dismissed", "rev")
	wg.Go(func() { h.processGitHubEvent(dismissed.typ, []byte(dismissed.body)) })
	time.Sleep(50 * time.Millisecond) // let the dismissal run, or wait on the PR lock
	close(r.block)
	wg.Wait()

	if got := r.emoji(); len(got) != 0 {
		t.Fatalf("reactions = %v, want none", got)
	}
}
