package events

import (
	"context"
	"slices"
	"sync"
	"time"
)

// MergeWait is a merge an agent asked for that waits for the change's
// checks (agentapi's mergeWhenGreen).
type MergeWait struct {
	Key    string
	At     time.Time
	Unit   string
	Agent  string // who asked for it: <unit>/<agent>
	Person string // for whom
	Chat   string
	Change string // <unit>/<repo>#<number>
}

const mergeWaitSchema = `
CREATE TABLE IF NOT EXISTS merge_waits (
  key    text PRIMARY KEY,
  at     timestamptz NOT NULL,
  unit   text NOT NULL,
  agent  text NOT NULL,
  person text NOT NULL,
  chat   text NOT NULL,
  change text NOT NULL
);
`

func (p *Postgres) AddMergeWait(ctx context.Context, w MergeWait) error {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	_, err := p.Pool.Exec(ctx, `INSERT INTO merge_waits (key, at, unit, agent, person, chat, change) VALUES ($1, $2, $3, $4, $5, $6, $7)
ON CONFLICT (key) DO UPDATE SET at = excluded.at, agent = excluded.agent, person = excluded.person, chat = excluded.chat`,
		w.Key, w.At.UTC(), w.Unit, w.Agent, w.Person, w.Chat, w.Change)
	return err
}

func (p *Postgres) DeleteMergeWait(ctx context.Context, key string) error {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	_, err := p.Pool.Exec(ctx, "DELETE FROM merge_waits WHERE key = $1", key)
	return err
}

func (p *Postgres) MergeWaits(ctx context.Context) ([]MergeWait, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	rows, err := p.Pool.Query(ctx, "SELECT key, at, unit, agent, person, chat, change FROM merge_waits ORDER BY at")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []MergeWait
	for rows.Next() {
		var w MergeWait
		if err := rows.Scan(&w.Key, &w.At, &w.Unit, &w.Agent, &w.Person, &w.Chat, &w.Change); err != nil {
			return nil, err
		}
		out = append(out, w)
	}
	return out, rows.Err()
}

func (l *Lazy) AddMergeWait(ctx context.Context, w MergeWait) error {
	pg, err := l.get(ctx)
	if err != nil {
		return err
	}
	return pg.AddMergeWait(ctx, w)
}

func (l *Lazy) DeleteMergeWait(ctx context.Context, key string) error {
	pg, err := l.get(ctx)
	if err != nil {
		return err
	}
	return pg.DeleteMergeWait(ctx, key)
}

func (l *Lazy) MergeWaits(ctx context.Context) ([]MergeWait, error) {
	pg, err := l.get(ctx)
	if err != nil {
		return nil, err
	}
	return pg.MergeWaits(ctx)
}

// MemoryMergeWaits keeps them in memory, for tests.
type MemoryMergeWaits struct {
	mu   sync.Mutex
	list []MergeWait
}

func (m *MemoryMergeWaits) AddMergeWait(_ context.Context, w MergeWait) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.list = append(m.list, w)
	return nil
}

func (m *MemoryMergeWaits) DeleteMergeWait(_ context.Context, key string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.list = slices.DeleteFunc(m.list, func(w MergeWait) bool { return w.Key == key })
	return nil
}

func (m *MemoryMergeWaits) MergeWaits(context.Context) ([]MergeWait, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return slices.Clone(m.list), nil
}
