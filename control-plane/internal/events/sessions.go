package events

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
)

// An agent's session is what its harness (Pi) remembers of a chat: files of
// JSON lines that only grow. They are kept here as the agent works, so that
// its sandbox's volume is only a workspace: a sandbox that starts with an
// empty one goes on from here (sandbox/session.mjs, agentapi/sessions.go).

// SessionFile is one file of a session, and how much of it is kept.
type SessionFile struct {
	File string `json:"file"`
	Size int64  `json:"size"`
}

// SessionPatch is what a checkout in the workspace had changed and nothing
// else has yet: Patch against Commit of Remote. Left says why there is none.
type SessionPatch struct {
	Path   string `json:"path"`
	Remote string `json:"remote"`
	Commit string `json:"commit"`
	Patch  string `json:"patch,omitempty"`
	Left   string `json:"left,omitempty"`
}

// ErrSessionOffset: the piece does not go on where the file ends here.
var ErrSessionOffset = errors.New("the session's file does not end there")

// Sessions keeps the agents' sessions, by the name of their sandbox.
type Sessions interface {
	// SessionFiles are the files kept of session name, by name.
	SessionFiles(ctx context.Context, name string) ([]SessionFile, error)
	// SessionData is one of them, whole.
	SessionData(ctx context.Context, name, file string) ([]byte, error)
	// AddSession appends data to file, which must end at offset
	// (ErrSessionOffset); offset 0 begins the file anew.
	AddSession(ctx context.Context, name, file string, offset int64, data []byte) error
	// SetSessionPatches keeps what the workspace's checkouts have changed,
	// in place of what was kept before; SessionPatches reads it.
	SetSessionPatches(ctx context.Context, name string, patches []SessionPatch) error
	SessionPatches(ctx context.Context, name string) ([]SessionPatch, error)
	// IdleSessions names the sessions that nothing was added to since.
	IdleSessions(ctx context.Context, since time.Time) ([]string, error)
	// DeleteSession forgets session name.
	DeleteSession(ctx context.Context, name string) error
}

const sessionSchema = `
CREATE TABLE IF NOT EXISTS agent_sessions (
  name    text PRIMARY KEY,
  updated timestamptz NOT NULL,
  patches jsonb NOT NULL DEFAULT '[]'
);
CREATE TABLE IF NOT EXISTS agent_session_data (
  name text NOT NULL REFERENCES agent_sessions (name) ON DELETE CASCADE,
  file text NOT NULL,
  at   bigint NOT NULL,
  data bytea NOT NULL,
  PRIMARY KEY (name, file, at)
);
CREATE TABLE IF NOT EXISTS agent_images (
  agent   text PRIMARY KEY,
  image   text NOT NULL,
  updated timestamptz NOT NULL
);
`

func (p *Postgres) SessionFiles(ctx context.Context, name string) ([]SessionFile, error) {
	rows, err := p.Pool.Query(ctx, `SELECT file, sum(length(data))::bigint FROM agent_session_data WHERE name = $1 GROUP BY file ORDER BY file`, name)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (SessionFile, error) {
		var f SessionFile
		err := r.Scan(&f.File, &f.Size)
		return f, err
	})
}

func (p *Postgres) SessionData(ctx context.Context, name, file string) ([]byte, error) {
	rows, err := p.Pool.Query(ctx, `SELECT data FROM agent_session_data WHERE name = $1 AND file = $2 ORDER BY at`, name, file)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out, piece []byte
	for rows.Next() {
		if err := rows.Scan(&piece); err != nil {
			return nil, err
		}
		out = append(out, piece...)
	}
	return out, rows.Err()
}

func (p *Postgres) AddSession(ctx context.Context, name, file string, offset int64, data []byte) error {
	return pgx.BeginFunc(ctx, p.Pool, func(tx pgx.Tx) error {
		// The row locks the session: pieces are added one after another.
		if _, err := tx.Exec(ctx, `INSERT INTO agent_sessions (name, updated) VALUES ($1, now()) ON CONFLICT (name) DO UPDATE SET updated = now()`, name); err != nil {
			return err
		}
		if offset == 0 {
			if _, err := tx.Exec(ctx, `DELETE FROM agent_session_data WHERE name = $1 AND file = $2`, name, file); err != nil {
				return err
			}
		}
		var size int64
		if err := tx.QueryRow(ctx, `SELECT coalesce(sum(length(data)), 0)::bigint FROM agent_session_data WHERE name = $1 AND file = $2`, name, file).Scan(&size); err != nil {
			return err
		}
		if size != offset {
			return ErrSessionOffset
		}
		if len(data) == 0 {
			return nil
		}
		_, err := tx.Exec(ctx, `INSERT INTO agent_session_data (name, file, at, data) VALUES ($1, $2, $3, $4)`, name, file, offset, data)
		return err
	})
}

func (p *Postgres) SetSessionPatches(ctx context.Context, name string, patches []SessionPatch) error {
	if patches == nil {
		patches = []SessionPatch{}
	}
	data, err := json.Marshal(patches)
	if err != nil {
		return err
	}
	_, err = p.Pool.Exec(ctx, `INSERT INTO agent_sessions (name, updated, patches) VALUES ($1, now(), $2) ON CONFLICT (name) DO UPDATE SET updated = now(), patches = $2`, name, data)
	return err
}

func (p *Postgres) SessionPatches(ctx context.Context, name string) ([]SessionPatch, error) {
	var data []byte
	err := p.Pool.QueryRow(ctx, `SELECT patches FROM agent_sessions WHERE name = $1`, name).Scan(&data)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	var out []SessionPatch
	return out, json.Unmarshal(data, &out)
}

func (p *Postgres) IdleSessions(ctx context.Context, since time.Time) ([]string, error) {
	rows, err := p.Pool.Query(ctx, `SELECT name FROM agent_sessions WHERE updated < $1 ORDER BY name`, since)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
}

func (p *Postgres) DeleteSession(ctx context.Context, name string) error {
	_, err := p.Pool.Exec(ctx, `DELETE FROM agent_sessions WHERE name = $1`, name)
	return err
}

// AgentImages remembers the image last built for each agent with packages
// of its own (agentapi/images.go).
type AgentImages interface {
	AgentImage(ctx context.Context, agent string) (string, error) // "": none yet
	SetAgentImage(ctx context.Context, agent, image string) error
}

func (p *Postgres) AgentImage(ctx context.Context, agent string) (string, error) {
	var image string
	err := p.Pool.QueryRow(ctx, `SELECT image FROM agent_images WHERE agent = $1`, agent).Scan(&image)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	return image, err
}

func (p *Postgres) SetAgentImage(ctx context.Context, agent, image string) error {
	_, err := p.Pool.Exec(ctx, `INSERT INTO agent_images (agent, image, updated) VALUES ($1, $2, now()) ON CONFLICT (agent) DO UPDATE SET image = $2, updated = now()`, agent, image)
	return err
}
