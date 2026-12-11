package http

import (
	"context"
	"hash/fnv"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/adamantal/prmoji/internal/cleanup"
	"github.com/adamantal/prmoji/internal/config"
	"github.com/adamantal/prmoji/internal/github"
	"github.com/adamantal/prmoji/internal/signature"
	"github.com/adamantal/prmoji/internal/slack"
	"github.com/adamantal/prmoji/internal/store"
	"github.com/adamantal/prmoji/internal/util"
)

type Handlers struct {
	Cfg   config.Config
	Store *store.SQLiteStore
	Slack Reactor
	Log   *slog.Logger

	// prLocks serializes event handling and message ingest per PR (striped by URL hash),
	// so a backfill cannot re-add an emoji that a concurrent dismissal or reopen removes.
	prLocks [64]sync.Mutex
}

// lockPR locks the PR's stripe and returns the unlock func.
func (h *Handlers) lockPR(prURL string) func() {
	f := fnv.New32a()
	_, _ = f.Write([]byte(prURL))
	m := &h.prLocks[f.Sum32()%uint32(len(h.prLocks))]
	m.Lock()
	return m.Unlock
}

// Reactor adds and removes Slack reactions; *slack.Client implements it.
type Reactor interface {
	AddReaction(ctx context.Context, channel, timestamp, emojiName string) error
	RemoveReaction(ctx context.Context, channel, timestamp, emojiName string) error
}

func (h *Handlers) Register(mux *http.ServeMux) {
	mux.HandleFunc("GET /", h.handleOK)
	mux.HandleFunc("GET /healthz", h.handleOK)
	mux.HandleFunc("POST /event/slack", h.handleSlackEvent)
	mux.HandleFunc("POST /event/github", h.handleGitHubEvent)
	mux.HandleFunc("POST /cleanup/", h.handleCleanup)
}

func (h *Handlers) handleOK(w http.ResponseWriter, _ *http.Request) {
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte("OK"))
}

func (h *Handlers) handleSlackEvent(w http.ResponseWriter, r *http.Request) {
	body, err := readBody(r, 1<<20)
	if err != nil {
		h.Log.Warn("read slack body failed", "err", err)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("OK"))
		return
	}

	if err := signature.VerifySlack(h.Cfg.SlackSigningSecret, body, r.Header.Get("X-Slack-Request-Timestamp"), r.Header.Get("X-Slack-Signature"), time.Now()); err != nil {
		h.Log.Warn("rejected slack request", "err", err, "remote", r.RemoteAddr)
		w.WriteHeader(http.StatusUnauthorized)
		return
	}

	env, err := slack.ParseEnvelope(body)
	if err != nil {
		h.Log.Warn("parse slack payload failed", "err", err)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("OK"))
		return
	}

	if strings.TrimSpace(env.Challenge) != "" {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(env.Challenge))
		return
	}

	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte("OK"))

	go h.processSlackEvent(body)
}

func (h *Handlers) processSlackEvent(body []byte) {
	env, err := slack.ParseEnvelope(body)
	if err != nil {
		h.Log.Warn("parse slack payload failed", "err", err)
		return
	}
	if env.Event.Text == "" || env.Event.Channel == "" || env.Event.EventTS == "" {
		h.Log.Debug("discarding empty slack message", "event", env.Event)
		return
	}

	urls := slack.ExtractPRURLs(env.Event.Text)
	if len(urls) == 0 {
		h.Log.Debug("discarding slack message without PR URLs", "channel", env.Event.Channel, "text", env.Event.Text)
		return
	}

	found := len(urls)
	if found > util.MaxPRsPerMessage {
		h.Log.Info("truncating PR URLs over limit",
			"channel", env.Event.Channel,
			"limit", util.MaxPRsPerMessage,
			"found", found,
		)
		urls = urls[:util.MaxPRsPerMessage]
	}

	h.Log.Debug("ingesting slack message with PR URLs", "channel", env.Event.Channel, "count", len(urls), "found", found)
	for i, u := range urls {
		h.ingestPR(u, env.Event.Channel, env.Event.EventTS, i)
	}

	h.Log.Info("slack message ingested", "count", len(urls), "found", found, "channel", env.Event.Channel)
}

// ingestPR stores the message mapping and adds the reactions for the PR's earlier events.
func (h *Handlers) ingestPR(prURL, channel, ts string, slotIndex int) {
	defer h.lockPR(prURL)()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	if err := h.Store.InsertPRMessage(ctx, prURL, channel, ts, slotIndex); err != nil {
		h.Log.Error("insert pr message failed", "err", err, "pr_url", prURL, "slot_index", slotIndex)
		return
	}

	st, err := h.Store.GetPRState(ctx, prURL)
	if err != nil {
		h.Log.Error("get pr state failed", "err", err, "pr_url", prURL)
		return
	}
	events := st.Events()
	for _, c := range events {
		emoji := h.Cfg.EmojiPools.EmojiFor(c, slotIndex)
		if err := h.Slack.AddReaction(ctx, channel, ts, emoji); err != nil {
			h.Log.Error("backfill reaction failed", "err", err, "pr_url", prURL, "channel", channel, "ts", ts, "slot_index", slotIndex, "emoji", emoji)
		}
	}
	if len(events) > 0 {
		h.Log.Info("backfilled reactions", "pr_url", prURL, "channel", channel, "count", len(events))
	}
}

func (h *Handlers) handleGitHubEvent(w http.ResponseWriter, r *http.Request) {
	body, err := readBody(r, 2<<20)
	if err != nil {
		h.Log.Warn("read github body failed", "err", err)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("OK"))
		return
	}

	if err := signature.VerifyGitHub(h.Cfg.GitHubWebhookSecret, body, r.Header.Get("X-Hub-Signature-256")); err != nil {
		h.Log.Warn("rejected github request", "err", err, "remote", r.RemoteAddr)
		w.WriteHeader(http.StatusUnauthorized)
		return
	}

	eventType := r.Header.Get("X-GitHub-Event")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte("OK"))

	go h.processGitHubEvent(eventType, body)
}

func (h *Handlers) processGitHubEvent(eventType string, body []byte) {
	class, ok := github.Classify(eventType, body)
	if !ok {
		return
	}
	if class.PRURL == "" {
		return
	}

	if class.Action == github.ActionCommented {
		who := strings.ToLower(strings.TrimSpace(class.Commenter))
		for _, ignored := range h.Cfg.IgnoredCommenters {
			if who != "" && who == ignored {
				h.Log.Info("suppressed comment reaction", "pr_url", class.PRURL, "commenter", who)
				return
			}
		}
		if h.Cfg.SuppressAuthorComments {
			author := strings.ToLower(strings.TrimSpace(class.Author))
			if who != "" && who == author {
				h.Log.Info("suppressed author self-comment reaction", "pr_url", class.PRURL, "commenter", who)
				return
			}
		}
	}

	defer h.lockPR(class.PRURL)()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	if err := h.Store.RecordPREvent(ctx, class); err != nil {
		h.Log.Error("record pr event failed", "err", err, "pr_url", class.PRURL)
	}

	msgs, err := h.Store.ListMessagesByPRURL(ctx, class.PRURL)
	if err != nil {
		h.Log.Error("list messages failed", "err", err, "pr_url", class.PRURL)
		return
	}
	if len(msgs) == 0 {
		return
	}

	for _, m := range msgs {
		if class.Action.RemovesReaction() {
			for _, emoji := range h.Cfg.EmojiPools.EmojisToRemove(class.Action, m.SlotIndex) {
				if err := h.Slack.RemoveReaction(ctx, m.MessageChannel, m.MessageTimestamp, emoji); err != nil {
					h.Log.Error("remove reaction failed", "err", err, "pr_url", class.PRURL, "channel", m.MessageChannel, "ts", m.MessageTimestamp, "slot_index", m.SlotIndex, "emoji", emoji)
				}
			}
			continue
		}
		emoji := h.Cfg.EmojiPools.EmojiFor(class, m.SlotIndex)
		if err := h.Slack.AddReaction(ctx, m.MessageChannel, m.MessageTimestamp, emoji); err != nil {
			h.Log.Error("add reaction failed", "err", err, "pr_url", class.PRURL, "channel", m.MessageChannel, "ts", m.MessageTimestamp, "slot_index", m.SlotIndex, "emoji", emoji)
		}
	}

	// Closed PRs keep their mappings so a reopen can remove the closed emoji; retention cleanup drops them later.
	if class.Action == github.ActionMerged {
		if err := h.Store.DeleteByPRURL(ctx, class.PRURL); err != nil {
			h.Log.Error("delete mappings failed", "err", err, "pr_url", class.PRURL)
		}
	}

	h.Log.Info("processed github event", "event", eventType, "action", string(class.Action), "pr_url", class.PRURL, "messages", len(msgs))
}

func (h *Handlers) handleCleanup(w http.ResponseWriter, r *http.Request) {
	_ = r
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	_, err := cleanup.Run(ctx, h.Store, h.Cfg.RetentionDays, time.Now())
	if err != nil {
		h.Log.Error("cleanup failed", "err", err)
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte("OK"))
}

func readBody(r *http.Request, limit int64) ([]byte, error) {
	defer r.Body.Close()
	lr := io.LimitReader(r.Body, limit)
	return io.ReadAll(lr)
}
