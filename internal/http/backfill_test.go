package http

import (
	"context"
	"io"
	"log/slog"
	"path/filepath"
	"slices"
	"sync"
	"testing"

	"github.com/adamantal/prmoji/internal/config"
	"github.com/adamantal/prmoji/internal/store"
	"github.com/adamantal/prmoji/internal/util"
)

type fakeReactor struct {
	mu    sync.Mutex
	added []string
}

func (f *fakeReactor) AddReaction(_ context.Context, _, _, emoji string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.added = append(f.added, emoji)
	return nil
}

func (f *fakeReactor) RemoveReaction(context.Context, string, string, string) error { return nil }

const prURL = "https://github.com/acme/web/pull/42"

func reviewEvent(action, state, reviewer string) string {
	return `{"action":"` + action + `","review":{"state":"` + state + `","user":{"login":"` + reviewer + `"}},` +
		`"pull_request":{"html_url":"` + prURL + `","user":{"login":"author"}}}`
}

func TestBackfillOnIngest(t *testing.T) {
	type ghEvent struct{ typ, body string }
	merged := ghEvent{"pull_request", `{"action":"closed","pull_request":{"merged":true,"html_url":"` + prURL + `"}}`}
	tests := []struct {
		name   string
		events []ghEvent
		want   []string
	}{
		{"no earlier events", nil, nil},
		{"approved", []ghEvent{{"pull_request_review", reviewEvent("submitted", "approved", "rev")}}, []string{"white_check_mark"}},
		{"approved and merged", []ghEvent{{"pull_request_review", reviewEvent("submitted", "approved", "rev")}, merged}, []string{"white_check_mark", "pr-merged"}},
		{"approval dismissed", []ghEvent{{"pull_request_review", reviewEvent("submitted", "approved", "rev")}, {"pull_request_review", reviewEvent("dismissed", "dismissed", "rev")}}, nil},
		{"author self-comment is not recorded", []ghEvent{{"pull_request_review", reviewEvent("submitted", "commented", "author")}}, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			st, err := store.NewSQLiteStore(filepath.Join(t.TempDir(), "test.db"))
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = st.Close() })
			slackFake := &fakeReactor{}
			h := &Handlers{
				Cfg:   config.Config{EmojiPools: util.DefaultEmojiPools(), SuppressAuthorComments: true},
				Store: st,
				Slack: slackFake,
				Log:   slog.New(slog.NewTextHandler(io.Discard, nil)),
			}

			for _, e := range tt.events {
				h.processGitHubEvent(e.typ, []byte(e.body))
			}
			if len(slackFake.added) != 0 {
				t.Fatalf("reacted before any message: %v", slackFake.added)
			}

			h.processSlackEvent([]byte(`{"event":{"text":"please review <` + prURL + `>","channel":"C1","event_ts":"1.2"}}`))
			if !slices.Equal(slackFake.added, tt.want) {
				t.Fatalf("reactions = %v, want %v", slackFake.added, tt.want)
			}
		})
	}
}
