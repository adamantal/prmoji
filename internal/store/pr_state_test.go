package store

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/adamantal/prmoji/internal/github"
)

func newTestStore(t *testing.T) *SQLiteStore {
	t.Helper()
	s, err := NewSQLiteStore(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

func TestRecordPREvent(t *testing.T) {
	t.Parallel()
	const pr = "https://github.com/a/b/pull/1"
	ev := func(a github.Action, commenter string) github.Classification {
		return github.Classification{Action: a, PRURL: pr, Commenter: commenter}
	}
	tests := []struct {
		name   string
		events []github.Classification
		want   PRState
	}{
		{"no events", nil, PRState{}},
		{"comment", []github.Classification{ev(github.ActionCommented, "a")}, PRState{Commented: true}},
		{"copilot comment", []github.Classification{ev(github.ActionCommented, "copilot-pull-request-reviewer[bot]")}, PRState{CopilotCommented: true}},
		{"approve and merge", []github.Classification{ev(github.ActionApproved, "a"), ev(github.ActionMerged, "")}, PRState{Approved: true, Merged: true}},
		{"dismissal clears both reviews", []github.Classification{ev(github.ActionApproved, "a"), ev(github.ActionChangesRequested, "b"), ev(github.ActionReviewDismissed, "a")}, PRState{}},
		{"approval after dismissal", []github.Classification{ev(github.ActionApproved, "a"), ev(github.ActionReviewDismissed, "a"), ev(github.ActionApproved, "a")}, PRState{Approved: true}},
		{"reopen clears closed", []github.Classification{ev(github.ActionClosed, ""), ev(github.ActionReopened, "")}, PRState{}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			s := newTestStore(t)
			ctx := context.Background()
			for _, e := range tt.events {
				if err := s.RecordPREvent(ctx, e); err != nil {
					t.Fatal(err)
				}
			}
			got, err := s.GetPRState(ctx, pr)
			if err != nil {
				t.Fatal(err)
			}
			if got != tt.want {
				t.Fatalf("got %+v, want %+v", got, tt.want)
			}
		})
	}
}

func TestDeleteOlderThanDate_prState(t *testing.T) {
	t.Parallel()
	s := newTestStore(t)
	ctx := context.Background()
	const pr = "https://github.com/a/b/pull/1"
	if err := s.RecordPREvent(ctx, github.Classification{Action: github.ActionApproved, PRURL: pr}); err != nil {
		t.Fatal(err)
	}

	if _, err := s.DeleteOlderThanDate(ctx, time.Now().AddDate(0, 0, -1)); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.GetPRState(ctx, pr); !got.Approved {
		t.Fatal("a fresh state was deleted")
	}

	if _, err := s.DeleteOlderThanDate(ctx, time.Now().AddDate(0, 0, 2)); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.GetPRState(ctx, pr); got != (PRState{}) {
		t.Fatalf("an old state was kept: %+v", got)
	}
}
