package config

import (
	"errors"
	"fmt"
	"strings"

	"github.com/adamantal/prmoji/internal/util"
	"github.com/spf13/viper"
)

type Config struct {
	SlackToken             string
	SlackSigningSecret     string
	GitHubWebhookSecret    string
	GitHubToken            string
	Port                   int
	LogLevel               string
	IgnoredCommenters      []string
	SuppressAuthorComments bool
	RetentionDays          int
	DBPath                 string
	EmojiPools             util.EmojiPools
}

func Load() (Config, error) {
	v := viper.New()
	v.AutomaticEnv()
	v.SetEnvKeyReplacer(strings.NewReplacer(".", "_"))

	v.SetDefault("PORT", 5000)
	v.SetDefault("LOG_LEVEL", "info")
	v.SetDefault("RETENTION_DAYS", 90)
	v.SetDefault("DB_PATH", "./prmoji.db")
	v.SetDefault("IGNORED_COMMENTERS", "")
	v.SetDefault("SUPPRESS_AUTHOR_COMMENTS", true)

	cfg := Config{
		SlackToken:          v.GetString("SLACK_TOKEN"),
		SlackSigningSecret:  v.GetString("SLACK_SIGNING_SECRET"),
		GitHubWebhookSecret: v.GetString("GITHUB_WEBHOOK_SECRET"),
		GitHubToken:         v.GetString("GITHUB_TOKEN"),
		Port:                v.GetInt("PORT"),
		LogLevel:            v.GetString("LOG_LEVEL"),
		RetentionDays:       v.GetInt("RETENTION_DAYS"),
		DBPath:              v.GetString("DB_PATH"),
	}

	cfg.IgnoredCommenters = strings.Split(v.GetString("IGNORED_COMMENTERS"), ",")
	cfg.SuppressAuthorComments = v.GetBool("SUPPRESS_AUTHOR_COMMENTS")

	if strings.TrimSpace(cfg.SlackToken) == "" {
		return Config{}, errors.New("SLACK_TOKEN is required")
	}
	if strings.TrimSpace(cfg.SlackSigningSecret) == "" {
		return Config{}, errors.New("SLACK_SIGNING_SECRET is required")
	}
	if strings.TrimSpace(cfg.GitHubWebhookSecret) == "" {
		return Config{}, errors.New("GITHUB_WEBHOOK_SECRET is required")
	}
	if cfg.Port <= 0 || cfg.Port > 65535 {
		return Config{}, fmt.Errorf("invalid PORT: %d", cfg.Port)
	}
	if cfg.RetentionDays <= 0 {
		return Config{}, fmt.Errorf("invalid RETENTION_DAYS: %d", cfg.RetentionDays)
	}
	if strings.TrimSpace(cfg.DBPath) == "" {
		return Config{}, errors.New("DB_PATH cannot be empty")
	}

	pools, err := loadEmojiPools(v)
	if err != nil {
		return Config{}, err
	}
	cfg.EmojiPools = pools

	return cfg, nil
}
