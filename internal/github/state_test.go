package github

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"testing"

	gh "github.com/google/go-github/v82/github"
)

func review(login, state string) *gh.PullRequestReview {
	return &gh.PullRequestReview{User: &gh.User{Login: gh.Ptr(login)}, State: gh.Ptr(state)}
}

func TestStateActions(t *testing.T) {
	open := &gh.PullRequest{State: gh.Ptr("open")}
	tests := []struct {
		name    string
		pr      *gh.PullRequest
		reviews []*gh.PullRequestReview
		want    []Action
	}{
		{"open, no reviews", open, nil, nil},
		{"comments only", open, []*gh.PullRequestReview{review("a", "COMMENTED")}, nil},
		{"approved", open, []*gh.PullRequestReview{review("a", "COMMENTED"), review("a", "APPROVED")}, []Action{ActionApproved}},
		{"approval then changes requested by same reviewer", open, []*gh.PullRequestReview{review("a", "APPROVED"), review("a", "CHANGES_REQUESTED")}, []Action{ActionChangesRequested}},
		{"approval later dismissed", open, []*gh.PullRequestReview{review("a", "APPROVED"), review("a", "DISMISSED")}, nil},
		{"comment after approval keeps approval", open, []*gh.PullRequestReview{review("a", "APPROVED"), review("a", "COMMENTED")}, []Action{ActionApproved}},
		{"two reviewers disagree", open, []*gh.PullRequestReview{review("a", "APPROVED"), review("b", "CHANGES_REQUESTED")}, []Action{ActionApproved, ActionChangesRequested}},
		{"approved and merged", &gh.PullRequest{State: gh.Ptr("closed"), Merged: gh.Ptr(true)}, []*gh.PullRequestReview{review("a", "APPROVED")}, []Action{ActionApproved, ActionMerged}},
		{"closed unmerged", &gh.PullRequest{State: gh.Ptr("closed"), Merged: gh.Ptr(false)}, nil, []Action{ActionClosed}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := stateActions(tt.pr, tt.reviews); !slices.Equal(got, tt.want) {
				t.Fatalf("got %v, want %v", got, tt.want)
			}
		})
	}
}

func TestStateFetcher_Actions(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /repos/acme/web/pulls/42", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"state":"closed","merged":true}`))
	})
	mux.HandleFunc("GET /repos/acme/web/pulls/42/reviews", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`[{"state":"APPROVED","user":{"login":"a"}}]`))
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	f := &StateFetcher{client: gh.NewClient(nil)}
	f.client.BaseURL, _ = url.Parse(srv.URL + "/")

	got, err := f.Actions(context.Background(), "https://github.com/acme/web/pull/42")
	if err != nil {
		t.Fatal(err)
	}
	if want := []Action{ActionApproved, ActionMerged}; !slices.Equal(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}

	if _, err := f.Actions(context.Background(), "https://github.com/acme/web/issues/42"); err == nil {
		t.Fatal("want an error for a non-PR URL")
	}
}
