package config

import (
	"strings"
	"testing"
)

func setRequiredEnv(t *testing.T) {
	t.Helper()
	t.Setenv("SLACK_TOKEN", "xoxb-test")
	t.Setenv("SLACK_SIGNING_SECRET", "slack-secret")
	t.Setenv("GITHUB_WEBHOOK_SECRET", "github-secret")
}

func TestLoad_requiresWebhookSecrets(t *testing.T) {
	for _, key := range []string{"SLACK_SIGNING_SECRET", "GITHUB_WEBHOOK_SECRET"} {
		t.Run(key, func(t *testing.T) {
			setRequiredEnv(t)
			t.Setenv(key, "")
			_, err := Load()
			if err == nil || !strings.Contains(err.Error(), key) {
				t.Fatalf("err = %v, want one naming %s", err, key)
			}
		})
	}
}
