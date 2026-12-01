package http

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/adamantal/prmoji/internal/config"
)

const (
	githubSecret = "github-secret"
	slackSecret  = "slack-secret"
)

func newMux() *http.ServeMux {
	h := &Handlers{
		Cfg: config.Config{GitHubWebhookSecret: githubSecret, SlackSigningSecret: slackSecret},
		Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
	}
	mux := http.NewServeMux()
	h.Register(mux)
	return mux
}

func mac(secret, msg string) string {
	m := hmac.New(sha256.New, []byte(secret))
	m.Write([]byte(msg))
	return hex.EncodeToString(m.Sum(nil))
}

func serve(req *http.Request) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	newMux().ServeHTTP(rec, req)
	return rec
}

func TestGitHubEvent_signature(t *testing.T) {
	// "ping" is not classified, so an accepted request stops before the store and Slack.
	body := `{"zen":"hi"}`
	tests := []struct {
		name   string
		header string
		want   int
	}{
		{"valid", "sha256=" + mac(githubSecret, body), http.StatusOK},
		{"unsigned", "", http.StatusUnauthorized},
		{"wrong secret", "sha256=" + mac("other", body), http.StatusUnauthorized},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "/event/github", strings.NewReader(body))
			req.Header.Set("X-GitHub-Event", "ping")
			if tt.header != "" {
				req.Header.Set("X-Hub-Signature-256", tt.header)
			}
			if got := serve(req).Code; got != tt.want {
				t.Fatalf("status = %d, want %d", got, tt.want)
			}
		})
	}
}

func TestSlackEvent_signature(t *testing.T) {
	// A url_verification challenge is answered inline, so an accepted request needs no store or Slack.
	body := `{"type":"url_verification","challenge":"abc"}`
	ts := strconv.FormatInt(time.Now().Unix(), 10)
	tests := []struct {
		name   string
		header string
		want   int
	}{
		{"valid", "v0=" + mac(slackSecret, "v0:"+ts+":"+body), http.StatusOK},
		{"unsigned", "", http.StatusUnauthorized},
		{"wrong secret", "v0=" + mac("other", "v0:"+ts+":"+body), http.StatusUnauthorized},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "/event/slack", strings.NewReader(body))
			req.Header.Set("X-Slack-Request-Timestamp", ts)
			if tt.header != "" {
				req.Header.Set("X-Slack-Signature", tt.header)
			}
			rec := serve(req)
			if rec.Code != tt.want {
				t.Fatalf("status = %d, want %d", rec.Code, tt.want)
			}
			if tt.want == http.StatusOK && rec.Body.String() != "abc" {
				t.Fatalf("body = %q, want the challenge", rec.Body.String())
			}
		})
	}
}
