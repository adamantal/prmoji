package github

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	gh "github.com/google/go-github/v82/github"
)

// StateFetcher reads a PR's current state from the GitHub API, so a Slack message
// posted after a review or merge still gets the matching reactions.
type StateFetcher struct {
	client *gh.Client
}

func NewStateFetcher(token string) *StateFetcher {
	return &StateFetcher{client: gh.NewClient(nil).WithAuthToken(token)}
}

// Actions returns the reaction-adding actions that the PR's current state calls for.
func (f *StateFetcher) Actions(ctx context.Context, prURL string) ([]Action, error) {
	owner, repo, number, err := parsePRURL(prURL)
	if err != nil {
		return nil, err
	}

	pr, _, err := f.client.PullRequests.Get(ctx, owner, repo, number)
	if err != nil {
		return nil, fmt.Errorf("get pull request: %w", err)
	}

	var reviews []*gh.PullRequestReview
	opt := &gh.ListOptions{PerPage: 100}
	for {
		page, resp, err := f.client.PullRequests.ListReviews(ctx, owner, repo, number, opt)
		if err != nil {
			return nil, fmt.Errorf("list reviews: %w", err)
		}
		reviews = append(reviews, page...)
		if resp.NextPage == 0 {
			break
		}
		opt.Page = resp.NextPage
	}

	return stateActions(pr, reviews), nil
}

// stateActions keeps each reviewer's latest approving, blocking or dismissed review.
// Reviews come oldest first. A dismissed review counts as no review.
func stateActions(pr *gh.PullRequest, reviews []*gh.PullRequestReview) []Action {
	latest := map[string]string{}
	for _, r := range reviews {
		switch s := r.GetState(); s {
		case "APPROVED", "CHANGES_REQUESTED", "DISMISSED":
			latest[r.GetUser().GetLogin()] = s
		}
	}

	var approved, changesRequested bool
	for _, s := range latest {
		approved = approved || s == "APPROVED"
		changesRequested = changesRequested || s == "CHANGES_REQUESTED"
	}

	var out []Action
	if approved {
		out = append(out, ActionApproved)
	}
	if changesRequested {
		out = append(out, ActionChangesRequested)
	}
	switch {
	case pr.GetMerged():
		out = append(out, ActionMerged)
	case pr.GetState() == "closed":
		out = append(out, ActionClosed)
	}
	return out
}

func parsePRURL(prURL string) (owner, repo string, number int, err error) {
	parts := strings.Split(strings.TrimPrefix(prURL, "https://github.com/"), "/")
	if len(parts) != 4 || parts[2] != "pull" {
		return "", "", 0, fmt.Errorf("not a PR URL: %q", prURL)
	}
	number, err = strconv.Atoi(parts[3])
	if err != nil {
		return "", "", 0, fmt.Errorf("not a PR URL: %q", prURL)
	}
	return parts[0], parts[1], number, nil
}
