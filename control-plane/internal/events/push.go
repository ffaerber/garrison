package events

import (
	"context"
	"slices"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
)

// PushDevice is a browser or phone a person is told on, and what of
// (docs/notifications.md). ID is made of its address at the push service,
// so a browser that subscribes again is the same device.
type PushDevice struct {
	ID       string
	Person   string
	Name     string // as the person knows it, e.g. "Chrome on Android"
	Kinds    []string
	Endpoint string // where its push service takes messages for it: secret
	P256dh   string
	Auth     string
	At       time.Time
}

// Pushes keeps people's devices, Garrison's key for them, and what each
// person was told.
type Pushes interface {
	// PushKey is the key kept, or fresh, which is then kept.
	PushKey(ctx context.Context, fresh string) (string, error)
	// KeepPushDevice keeps d; the same browser's earlier entry, also
	// another person's who was signed in there, gives way.
	KeepPushDevice(ctx context.Context, d PushDevice) error
	// PushDevices are everybody's, the oldest first.
	PushDevices(ctx context.Context) ([]PushDevice, error)
	// DropPushDevice forgets device id of person.
	DropPushDevice(ctx context.Context, id, person string) error
	// TellOnce notes that person is told of keys now, and answers those
	// they were not told of before.
	TellOnce(ctx context.Context, person string, keys []string) ([]string, error)
}

// keepTold is how long it is known what a person was told: longer than
// anything waits unnoticed.
const keepTold = 180 * 24 * time.Hour

const pushSchema = `
CREATE TABLE IF NOT EXISTS push_key (
  one boolean PRIMARY KEY DEFAULT true CHECK (one),
  key text NOT NULL
);
CREATE TABLE IF NOT EXISTS push_devices (
  id       text PRIMARY KEY,
  person   text NOT NULL,
  name     text NOT NULL,
  kinds    text[] NOT NULL,
  endpoint text NOT NULL,
  p256dh   text NOT NULL,
  auth     text NOT NULL,
  at       timestamptz NOT NULL
);
CREATE TABLE IF NOT EXISTS push_told (
  person text NOT NULL,
  key    text NOT NULL,
  at     timestamptz NOT NULL,
  PRIMARY KEY (person, key)
);
`

func (p *Postgres) PushKey(ctx context.Context, fresh string) (string, error) {
	if _, err := p.Pool.Exec(ctx, `INSERT INTO push_key (key) VALUES ($1) ON CONFLICT DO NOTHING`, fresh); err != nil {
		return "", err
	}
	var key string
	err := p.Pool.QueryRow(ctx, `SELECT key FROM push_key`).Scan(&key)
	return key, err
}

func (p *Postgres) KeepPushDevice(ctx context.Context, d PushDevice) error {
	_, err := p.Pool.Exec(ctx, `INSERT INTO push_devices (id, person, name, kinds, endpoint, p256dh, auth, at)
VALUES ($1, $2, $3, $4, $5, $6, $7, now())
ON CONFLICT (id) DO UPDATE SET person = $2, name = $3, kinds = $4, endpoint = $5, p256dh = $6, auth = $7`,
		d.ID, d.Person, d.Name, d.Kinds, d.Endpoint, d.P256dh, d.Auth)
	return err
}

func (p *Postgres) PushDevices(ctx context.Context) ([]PushDevice, error) {
	rows, err := p.Pool.Query(ctx, `SELECT id, person, name, kinds, endpoint, p256dh, auth, at FROM push_devices ORDER BY at, id`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (PushDevice, error) {
		var d PushDevice
		err := row.Scan(&d.ID, &d.Person, &d.Name, &d.Kinds, &d.Endpoint, &d.P256dh, &d.Auth, &d.At)
		return d, err
	})
}

func (p *Postgres) DropPushDevice(ctx context.Context, id, person string) error {
	_, err := p.Pool.Exec(ctx, `DELETE FROM push_devices WHERE id = $1 AND person = $2`, id, person)
	return err
}

func (p *Postgres) TellOnce(ctx context.Context, person string, keys []string) ([]string, error) {
	if len(keys) == 0 {
		return nil, nil
	}
	rows, err := p.Pool.Query(ctx, `INSERT INTO push_told (person, key, at)
SELECT $1, k, now() FROM unnest($2::text[]) AS k ON CONFLICT DO NOTHING RETURNING key`, person, keys)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
}

// PrunePushes forgets what was told long ago.
func (p *Postgres) PrunePushes(ctx context.Context) error {
	_, err := p.Pool.Exec(ctx, `DELETE FROM push_told WHERE at < $1`, time.Now().Add(-keepTold))
	return err
}

func (l *Lazy) PushKey(ctx context.Context, fresh string) (string, error) {
	pg, err := l.get(ctx)
	if err != nil {
		return "", err
	}
	return pg.PushKey(ctx, fresh)
}

func (l *Lazy) KeepPushDevice(ctx context.Context, d PushDevice) error {
	pg, err := l.get(ctx)
	if err != nil {
		return err
	}
	return pg.KeepPushDevice(ctx, d)
}

func (l *Lazy) PushDevices(ctx context.Context) ([]PushDevice, error) {
	pg, err := l.get(ctx)
	if err != nil {
		return nil, err
	}
	return pg.PushDevices(ctx)
}

func (l *Lazy) DropPushDevice(ctx context.Context, id, person string) error {
	pg, err := l.get(ctx)
	if err != nil {
		return err
	}
	return pg.DropPushDevice(ctx, id, person)
}

func (l *Lazy) TellOnce(ctx context.Context, person string, keys []string) ([]string, error) {
	pg, err := l.get(ctx)
	if err != nil {
		return nil, err
	}
	return pg.TellOnce(ctx, person, keys)
}

// MemoryPushes keeps devices in memory, for tests.
type MemoryPushes struct {
	mu      sync.Mutex
	key     string
	devices []PushDevice
	told    map[string]bool
}

func (m *MemoryPushes) PushKey(_ context.Context, fresh string) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.key == "" {
		m.key = fresh
	}
	return m.key, nil
}

func (m *MemoryPushes) KeepPushDevice(_ context.Context, d PushDevice) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	d.At = time.Now()
	if i := slices.IndexFunc(m.devices, func(x PushDevice) bool { return x.ID == d.ID }); i >= 0 {
		d.At = m.devices[i].At
		m.devices[i] = d
		return nil
	}
	m.devices = append(m.devices, d)
	return nil
}

func (m *MemoryPushes) PushDevices(context.Context) ([]PushDevice, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return slices.Clone(m.devices), nil
}

func (m *MemoryPushes) DropPushDevice(_ context.Context, id, person string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.devices = slices.DeleteFunc(m.devices, func(d PushDevice) bool { return d.ID == id && d.Person == person })
	return nil
}

func (m *MemoryPushes) TellOnce(_ context.Context, person string, keys []string) ([]string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.told == nil {
		m.told = map[string]bool{}
	}
	var fresh []string
	for _, k := range keys {
		if !m.told[person+"\n"+k] {
			m.told[person+"\n"+k] = true
			fresh = append(fresh, k)
		}
	}
	return fresh, nil
}
