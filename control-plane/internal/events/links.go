package events

import (
	"context"
	"slices"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
)

// AppLink is a share link: whoever has it opens one app of a unit without
// an account, as a guest, until it ends (docs/sharing.md). A person makes
// it in the app; only a hash of its token is kept.
type AppLink struct {
	ID      int64
	Hash    string // of its token
	Unit    string
	App     string   // the stack's name in the unit; its environment is main
	Hosts   []string // the app's addresses when it was made: what it opens
	File    string   // one file of the unit's library, which is all it opens then
	By      string   // who made it
	At      time.Time
	Expires time.Time // when it ends, or ended if it was taken back
}

// Open tells whether the link still works at now.
func (l AppLink) Open(now time.Time) bool { return now.Before(l.Expires) }

// Links keeps the share links.
type Links interface {
	// MakeLink keeps l and returns its ID.
	MakeLink(ctx context.Context, l AppLink) (int64, error)
	// OpenLinks are all links that still work, newest first.
	OpenLinks(ctx context.Context) ([]AppLink, error)
	// EndLink makes a link stop working now.
	EndLink(ctx context.Context, id int64) error
}

const linkSchema = `
CREATE TABLE IF NOT EXISTS app_links (
  id      bigserial PRIMARY KEY,
  hash    text NOT NULL UNIQUE,
  unit    text NOT NULL,
  app     text NOT NULL,
  hosts   text[] NOT NULL,
  made_by text NOT NULL,
  at      timestamptz NOT NULL,
  expires timestamptz NOT NULL
);
ALTER TABLE app_links ADD COLUMN IF NOT EXISTS file text NOT NULL DEFAULT '';
`

func (p *Postgres) MakeLink(ctx context.Context, l AppLink) (int64, error) {
	var id int64
	err := p.Pool.QueryRow(ctx, `INSERT INTO app_links (hash, unit, app, hosts, made_by, at, expires, file)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8) RETURNING id`, l.Hash, l.Unit, l.App, l.Hosts, l.By, l.At.UTC(), l.Expires.UTC(), l.File).Scan(&id)
	return id, err
}

func (p *Postgres) OpenLinks(ctx context.Context) ([]AppLink, error) {
	rows, err := p.Pool.Query(ctx, `SELECT id, hash, unit, app, hosts, made_by, at, expires, file FROM app_links WHERE expires > now() ORDER BY id DESC`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (AppLink, error) {
		var l AppLink
		err := row.Scan(&l.ID, &l.Hash, &l.Unit, &l.App, &l.Hosts, &l.By, &l.At, &l.Expires, &l.File)
		return l, err
	})
}

func (p *Postgres) EndLink(ctx context.Context, id int64) error {
	_, err := p.Pool.Exec(ctx, `UPDATE app_links SET expires = now() WHERE id = $1 AND expires > now()`, id)
	return err
}

// PruneLinks drops links that ended more than KeepInvites ago.
func (p *Postgres) PruneLinks(ctx context.Context) error {
	_, err := p.Pool.Exec(ctx, `DELETE FROM app_links WHERE expires < $1`, time.Now().Add(-KeepInvites))
	return err
}

func (l *Lazy) MakeLink(ctx context.Context, in AppLink) (int64, error) {
	pg, err := l.get(ctx)
	if err != nil {
		return 0, err
	}
	return pg.MakeLink(ctx, in)
}

func (l *Lazy) OpenLinks(ctx context.Context) ([]AppLink, error) {
	pg, err := l.get(ctx)
	if err != nil {
		return nil, err
	}
	return pg.OpenLinks(ctx)
}

func (l *Lazy) EndLink(ctx context.Context, id int64) error {
	pg, err := l.get(ctx)
	if err != nil {
		return err
	}
	return pg.EndLink(ctx, id)
}

// MemoryLinks keeps links in memory, for tests.
type MemoryLinks struct {
	mu   sync.Mutex
	list []AppLink
	Now  func() time.Time
	Err  error // what OpenLinks fails with, if set
}

func (m *MemoryLinks) now() time.Time {
	if m.Now != nil {
		return m.Now()
	}
	return time.Now()
}

func (m *MemoryLinks) MakeLink(_ context.Context, l AppLink) (int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	l.ID = int64(len(m.list) + 1)
	m.list = append(m.list, l)
	return l.ID, nil
}

func (m *MemoryLinks) OpenLinks(context.Context) ([]AppLink, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.Err != nil {
		return nil, m.Err
	}
	var out []AppLink
	for _, l := range slices.Backward(m.list) {
		if l.Open(m.now()) {
			out = append(out, l)
		}
	}
	return out, nil
}

func (m *MemoryLinks) EndLink(_ context.Context, id int64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i := range m.list {
		if m.list[i].ID == id && m.list[i].Open(m.now()) {
			m.list[i].Expires = m.now()
		}
	}
	return nil
}
