package store

import (
	"context"
	"database/sql"
	"fmt"
	"log/slog"
	"time"

	"github.com/adamantal/prmoji/internal/util"
	_ "github.com/mattn/go-sqlite3"
)

const (
	sqlCreateTablePRMessages = `CREATE TABLE IF NOT EXISTS pr_messages (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		inserted_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
		pr_url TEXT NOT NULL,
		message_channel TEXT,
		message_timestamp TEXT,
		slot_index INTEGER NOT NULL DEFAULT 0
	);`

	sqlCreateIndexPRMessagesPRURL = `CREATE INDEX IF NOT EXISTS idx_pr_messages_pr_url ON pr_messages(pr_url);`

	sqlCreateIndexPRMessagesInsertedAt = `CREATE INDEX IF NOT EXISTS idx_pr_messages_inserted_at ON pr_messages(inserted_at);`

	sqlAlterAddSlotIndex = `ALTER TABLE pr_messages ADD COLUMN slot_index INTEGER NOT NULL DEFAULT 0;`

	sqlInsertPRMessage = `INSERT INTO pr_messages(pr_url, message_channel, message_timestamp, slot_index) VALUES(?, ?, ?, ?);`

	sqlSelectMessagesByPRURL = `SELECT id, inserted_at, pr_url, message_channel, message_timestamp, slot_index FROM pr_messages WHERE pr_url = ?;`

	sqlDeleteMessagesByPRURL = `DELETE FROM pr_messages WHERE pr_url = ?;`

	sqlDeleteMessagesOlderThanDate = `DELETE FROM pr_messages WHERE date(inserted_at) < date(?);`
)

type Message struct {
	ID               int64
	InsertedAt       time.Time
	PRURL            string
	MessageChannel   string
	MessageTimestamp string
	SlotIndex        int
}

type SQLiteStore struct {
	db *sql.DB
}

func NewSQLiteStore(dbPath string) (*SQLiteStore, error) {
	db, err := sql.Open("sqlite3", dbPath)
	if err != nil {
		return nil, fmt.Errorf("open sqlite: %w", err)
	}

	// SQLite is easy to lock under concurrent writes; keep it simple.
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	db.SetConnMaxLifetime(0)

	s := &SQLiteStore{db: db}
	if err := s.initSchema(context.Background()); err != nil {
		_ = db.Close()
		return nil, err
	}
	return s, nil
}

func (s *SQLiteStore) Close() error {
	return s.db.Close()
}

func (s *SQLiteStore) initSchema(ctx context.Context) error {
	stmts := []string{
		sqlCreateTablePRMessages,
		sqlCreateIndexPRMessagesPRURL,
		sqlCreateIndexPRMessagesInsertedAt,
		sqlCreateTablePRState,
		sqlCreateIndexPRStateUpdatedAt,
	}
	for _, stmt := range stmts {
		if _, err := s.db.ExecContext(ctx, stmt); err != nil {
			return fmt.Errorf("init schema: %w", err)
		}
	}
	if err := s.migrateSlotIndex(ctx); err != nil {
		return err
	}
	slog.Info("sqlite schema initialized")
	return nil
}

func (s *SQLiteStore) migrateSlotIndex(ctx context.Context) error {
	has, err := s.columnExists(ctx, "pr_messages", "slot_index")
	if err != nil {
		return err
	}
	if has {
		return nil
	}
	if _, err := s.db.ExecContext(ctx, sqlAlterAddSlotIndex); err != nil {
		return fmt.Errorf("migrate slot_index: %w", err)
	}
	slog.Info("sqlite migrated: added slot_index column")
	return nil
}

func (s *SQLiteStore) columnExists(ctx context.Context, table, column string) (bool, error) {
	rows, err := s.db.QueryContext(ctx, "PRAGMA table_info("+table+")")
	if err != nil {
		return false, fmt.Errorf("pragma table_info: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var cid int
		var name, ctype string
		var notnull, pk int
		var dfltValue sql.NullString
		if err := rows.Scan(&cid, &name, &ctype, &notnull, &dfltValue, &pk); err != nil {
			return false, fmt.Errorf("scan table_info: %w", err)
		}
		if name == column {
			return true, nil
		}
	}
	return false, rows.Err()
}

func (s *SQLiteStore) InsertPRMessage(ctx context.Context, prURL, channel, ts string, slotIndex int) error {
	if slotIndex < 0 || slotIndex >= util.MaxPRsPerMessage {
		return fmt.Errorf("insert pr message: slot_index %d out of range 0..%d", slotIndex, util.MaxPRsPerMessage-1)
	}
	slog.Debug("inserting pr message", "pr_url", prURL, "channel", channel, "ts", ts, "slot_index", slotIndex)
	_, err := s.db.ExecContext(
		ctx,
		sqlInsertPRMessage,
		prURL,
		channel,
		ts,
		slotIndex,
	)
	if err != nil {
		return fmt.Errorf("insert pr message: %w", err)
	}
	return nil
}

func (s *SQLiteStore) ListMessagesByPRURL(ctx context.Context, prURL string) ([]Message, error) {
	rows, err := s.db.QueryContext(ctx,
		sqlSelectMessagesByPRURL,
		prURL,
	)
	if err != nil {
		return nil, fmt.Errorf("list messages: %w", err)
	}
	defer rows.Close()

	var out []Message
	for rows.Next() {
		var m Message
		if err := rows.Scan(&m.ID, &m.InsertedAt, &m.PRURL, &m.MessageChannel, &m.MessageTimestamp, &m.SlotIndex); err != nil {
			return nil, fmt.Errorf("scan message: %w", err)
		}
		out = append(out, m)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("rows: %w", err)
	}
	slog.Debug("listed messages by pr_url", "pr_url", prURL, "count", len(out))
	return out, nil
}

func (s *SQLiteStore) DeleteByPRURL(ctx context.Context, prURL string) error {
	slog.Debug("deleting messages by pr_url", "pr_url", prURL)
	_, err := s.db.ExecContext(ctx, sqlDeleteMessagesByPRURL, prURL)
	if err != nil {
		return fmt.Errorf("delete by pr_url: %w", err)
	}
	return nil
}

// DeleteOlderThanDate deletes message mappings inserted, and PR states last updated, strictly before cutoffDate (date-only compare).
func (s *SQLiteStore) DeleteOlderThanDate(ctx context.Context, cutoffDate time.Time) (int64, error) {
	cutoff := cutoffDate.UTC().Format("2006-01-02")
	var total int64
	for _, q := range []string{sqlDeleteMessagesOlderThanDate, sqlDeletePRStateOlderThanDate} {
		res, err := s.db.ExecContext(ctx, q, cutoff)
		if err != nil {
			return total, fmt.Errorf("delete older than: %w", err)
		}
		n, _ := res.RowsAffected()
		total += n
	}
	return total, nil
}
