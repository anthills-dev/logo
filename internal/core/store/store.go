package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	_ "modernc.org/sqlite"

	"anthillslogo/internal/core"
)

const cacheVersion = 2

const schema = `
CREATE TABLE IF NOT EXISTS logos (
	domain      TEXT PRIMARY KEY,
	version     INTEGER NOT NULL,
	page        TEXT NOT NULL,
	error       TEXT NOT NULL,
	logo_url    TEXT,
	logo_rel    TEXT,
	logo_mime   TEXT,
	logo_width  INTEGER,
	logo_height INTEGER,
	logo_bytes  INTEGER,
	fetched_at  INTEGER NOT NULL,
	expires_at  INTEGER NOT NULL,
	accessed_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS logos_accessed_at ON logos (accessed_at);
`

type SQLite struct {
	db         *sql.DB
	maxEntries int
}

func Open(path string, maxEntries int) (*SQLite, error) {
	db, err := sql.Open("sqlite", "file:"+path+"?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(schema); err != nil {
		db.Close()
		return nil, fmt.Errorf("init schema: %w", err)
	}
	return &SQLite{db: db, maxEntries: maxEntries}, nil
}

func (s *SQLite) Close() error {
	return s.db.Close()
}

func (s *SQLite) Get(ctx context.Context, domain string) (*core.Result, bool, error) {
	var (
		version            int
		fetchedAt, expires int64
		url, rel, mime     sql.NullString
		width, height, n   sql.NullInt64
		res                = &core.Result{Domain: domain}
	)
	err := s.db.QueryRowContext(ctx, `
		SELECT version, page, error, logo_url, logo_rel, logo_mime, logo_width, logo_height, logo_bytes, fetched_at, expires_at
		FROM logos WHERE domain = ?`, domain,
	).Scan(&version, &res.Page, &res.Error, &url, &rel, &mime, &width, &height, &n, &fetchedAt, &expires)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	now := time.Now()
	if version != cacheVersion || now.UnixMilli() >= expires {
		return nil, false, s.Delete(ctx, domain)
	}
	if _, err := s.db.ExecContext(ctx, `UPDATE logos SET accessed_at = ? WHERE domain = ?`, now.UnixMilli(), domain); err != nil {
		return nil, false, err
	}

	res.FetchedAt = time.UnixMilli(fetchedAt)
	if url.Valid {
		res.Best = &core.Candidate{
			URL:    url.String,
			Rel:    rel.String,
			MIME:   mime.String,
			Width:  int(width.Int64),
			Height: int(height.Int64),
			Bytes:  int(n.Int64),
		}
	}
	return res, true, nil
}

func (s *SQLite) Put(ctx context.Context, r *core.Result, ttl time.Duration) error {
	var url, rel, mime sql.NullString
	var width, height, n sql.NullInt64
	if b := r.Best; b != nil {
		url = sql.NullString{String: b.URL, Valid: true}
		rel = sql.NullString{String: b.Rel, Valid: true}
		mime = sql.NullString{String: b.MIME, Valid: true}
		width = sql.NullInt64{Int64: int64(b.Width), Valid: true}
		height = sql.NullInt64{Int64: int64(b.Height), Valid: true}
		n = sql.NullInt64{Int64: int64(b.Bytes), Valid: true}
	}
	now := time.Now()
	if _, err := s.db.ExecContext(ctx, `
		INSERT OR REPLACE INTO logos
			(domain, version, page, error, logo_url, logo_rel, logo_mime, logo_width, logo_height, logo_bytes, fetched_at, expires_at, accessed_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		r.Domain, cacheVersion, r.Page, r.Error, url, rel, mime, width, height, n,
		r.FetchedAt.UnixMilli(), now.Add(ttl).UnixMilli(), now.UnixMilli(),
	); err != nil {
		return err
	}
	_, err := s.db.ExecContext(ctx, `
		DELETE FROM logos WHERE domain IN (
			SELECT domain FROM logos ORDER BY accessed_at DESC LIMIT -1 OFFSET ?
		)`, s.maxEntries)
	return err
}

func (s *SQLite) Delete(ctx context.Context, domain string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM logos WHERE domain = ?`, domain)
	return err
}
