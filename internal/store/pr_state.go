package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/adamantal/prmoji/internal/github"
)

// pr_state holds, per PR, the reactions that its webhook events have called for so far.
// It is kept for every PR, so a Slack message posted after the events still gets them.
const (
	sqlCreateTablePRState = `CREATE TABLE IF NOT EXISTS pr_state (
		pr_url TEXT PRIMARY KEY,
		updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
		commented INTEGER NOT NULL DEFAULT 0,
		copilot_commented INTEGER NOT NULL DEFAULT 0,
		approved INTEGER NOT NULL DEFAULT 0,
		changes_requested INTEGER NOT NULL DEFAULT 0,
		merged INTEGER NOT NULL DEFAULT 0,
		closed INTEGER NOT NULL DEFAULT 0
	);`

	sqlCreateIndexPRStateUpdatedAt = `CREATE INDEX IF NOT EXISTS idx_pr_state_updated_at ON pr_state(updated_at);`

	sqlInsertPRState = `INSERT INTO pr_state(pr_url) VALUES(?) ON CONFLICT(pr_url) DO NOTHING;`

	sqlSelectPRState = `SELECT commented, copilot_commented, approved, changes_requested, merged, closed FROM pr_state WHERE pr_url = ?;`

	sqlDeletePRStateOlderThanDate = `DELETE FROM pr_state WHERE date(updated_at) < date(?);`
)

type PRState struct {
	Commented        bool
	CopilotCommented bool
	Approved         bool
	ChangesRequested bool
	Merged           bool
	Closed           bool
}

// Events returns one classification per reaction the state calls for, in the order a live PR would get them.
func (s PRState) Events() []github.Classification {
	var out []github.Classification
	if s.Commented {
		out = append(out, github.Classification{Action: github.ActionCommented})
	}
	if s.CopilotCommented {
		// EmojiFor picks the Copilot emoji from the commenter's login.
		out = append(out, github.Classification{Action: github.ActionCommented, Commenter: "Copilot"})
	}
	if s.Approved {
		out = append(out, github.Classification{Action: github.ActionApproved})
	}
	if s.ChangesRequested {
		out = append(out, github.Classification{Action: github.ActionChangesRequested})
	}
	if s.Merged {
		out = append(out, github.Classification{Action: github.ActionMerged})
	}
	if s.Closed {
		out = append(out, github.Classification{Action: github.ActionClosed})
	}
	return out
}

// RecordPREvent applies one classified event to the PR's state. The update sets only
// the columns the event changes, so concurrent events cannot overwrite each other.
func (s *SQLiteStore) RecordPREvent(ctx context.Context, c github.Classification) error {
	var set string
	switch c.Action {
	case github.ActionCommented:
		if github.IsCopilot(c.Commenter) {
			set = "copilot_commented = 1"
		} else {
			set = "commented = 1"
		}
	case github.ActionApproved:
		set = "approved = 1"
	case github.ActionChangesRequested:
		set = "changes_requested = 1"
	case github.ActionMerged:
		set = "merged = 1"
	case github.ActionClosed:
		set = "closed = 1"
	case github.ActionReviewDismissed:
		set = "approved = 0, changes_requested = 0"
	case github.ActionReopened:
		set = "closed = 0"
	default:
		return fmt.Errorf("record pr event: unknown action %q", c.Action)
	}

	if _, err := s.db.ExecContext(ctx, sqlInsertPRState, c.PRURL); err != nil {
		return fmt.Errorf("record pr event: %w", err)
	}
	if _, err := s.db.ExecContext(ctx, `UPDATE pr_state SET `+set+`, updated_at = CURRENT_TIMESTAMP WHERE pr_url = ?;`, c.PRURL); err != nil {
		return fmt.Errorf("record pr event: %w", err)
	}
	return nil
}

// GetPRState returns the PR's state. A PR with no recorded events has the zero state.
func (s *SQLiteStore) GetPRState(ctx context.Context, prURL string) (PRState, error) {
	var st PRState
	err := s.db.QueryRowContext(ctx, sqlSelectPRState, prURL).Scan(
		&st.Commented, &st.CopilotCommented, &st.Approved, &st.ChangesRequested, &st.Merged, &st.Closed,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return PRState{}, nil
	}
	if err != nil {
		return PRState{}, fmt.Errorf("get pr state: %w", err)
	}
	return st, nil
}
