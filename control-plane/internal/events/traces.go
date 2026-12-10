package events

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// A trace is what an agent did in one turn, step by step: its thinking,
// what it said, the tools it called and their results. The agent service
// records it as the turn runs; the dashboard shows it on the agent's page.
// A trace holds whatever the agent read for its person, private repos
// included, so it is shown like the answer it led to (TraceVisibility):
// a private chat's only to its person, a channel's or a routine's to the
// unit's people.

// Kinds of step.
const (
	StepThinking = "thinking"
	StepSays     = "says"
	StepTool     = "tool"   // a call: Tool, and its arguments in Text
	StepResult   = "result" // its result; Error if it failed
	StepError    = "error"  // the turn failed
)

// Step is one thing an agent did in a turn.
type Step struct {
	At    time.Time `json:"at"`
	Kind  string    `json:"kind"`
	Tool  string    `json:"tool,omitempty"`
	Text  string    `json:"text"`
	Error bool      `json:"error,omitempty"`
}

// Trace is one turn of an agent.
type Trace struct {
	ID        int64     `json:"id"`
	At        time.Time `json:"at"`
	Updated   time.Time `json:"updated"`
	Unit      string    `json:"unit"`
	Agent     string    `json:"agent"`  // unit/name, as it worked there
	Person    string    `json:"person"` // whom it worked for
	Chat      string    `json:"chat"`
	StartedBy string    `json:"started_by"`
	Shared    bool      `json:"shared"` // with the unit's people: a channel's or a routine's turn
	Status    string    `json:"status"` // running, ok, failed
	Task      string    `json:"task"`   // what it was asked, shortened
	Steps     []Step    `json:"steps,omitempty"`
	Calls     int       `json:"calls"` // tool calls
	// Parent is the turn that asked this one (ask_agent), or that this one
	// goes on from (after a person's answer); 0 for a run's first turn.
	// Chain is the chain of command the run follows, by name; "" for none.
	// Together they tie a run's turns into its story (Runs).
	Parent int64  `json:"parent,omitempty"`
	Chain  string `json:"chain,omitempty"`
	// Model is the LLM it ran on; Tokens what its calls of it took.
	Model  string `json:"model,omitempty"`
	Tokens Tokens `json:"tokens"`
}

// Tokens are what a turn's LLM calls took: In, the prompts sent (each call
// sends the whole conversation again, cached or not), and Out, what the
// model wrote, thinking included. As the provider reports them; 0 if it
// reports none.
type Tokens struct {
	In  int `json:"in"`
	Out int `json:"out"`
}

// Add adds o to t.
func (t *Tokens) Add(o Tokens) { t.In += o.In; t.Out += o.Out }

// Limits: a step's text and a trace's steps are cut, so one turn cannot
// fill the database.
const (
	MaxStepText   = 4000
	MaxTraceSteps = 400
	// KeepTraces is how long traces are kept.
	KeepTraces = 14 * 24 * time.Hour
)

// Shared tells whether a turn in chat is for the unit's people: one in its
// channel, or a routine's, whose answer goes there. Every other turn is a
// person's own.
func Shared(chat string) bool {
	return strings.HasPrefix(chat, "channel:") || strings.HasPrefix(chat, "routine:")
}

// TraceVisibility is who sees a trace: its person always; a shared one the
// people of its unit; root admins only garrison's shared ones, besides their
// own. Unlike the feed, root admins do not read everyone's turns.
func (v Visibility) SeesTrace(t Trace) bool {
	if v.Person != "" && t.Person == v.Person {
		return true
	}
	if !t.Shared {
		return false
	}
	return v.Members[t.Unit] || (v.All && t.Unit == PlatformUnit)
}

// PlatformUnit is garrison's own unit.
const PlatformUnit = "garrison"

// Tracer records traces: the agent service's side.
type Tracer interface {
	// Begin starts a trace; 0 if it cannot be recorded.
	Begin(ctx context.Context, t Trace) int64
	// Add appends steps to trace id.
	Add(ctx context.Context, id int64, steps ...Step)
	// End says how the turn ended: its status, tool calls and tokens.
	End(ctx context.Context, id int64, status string, calls int, tokens Tokens)
}

// EventKeeper keeps a turn's events as Pi sent them, beside its trace, for
// replay (docs/ideas.md, "Evals"): what the agent service's harness makes
// of them is tested again, with no LLM. Not every Tracer keeps them.
type EventKeeper interface {
	KeepEvents(ctx context.Context, id int64, events json.RawMessage)
}

// MaxTraceEvents is the most bytes of events a trace keeps; a turn with
// more keeps none.
const MaxTraceEvents = 4 << 20

// TraceQuery lists traces.
type TraceQuery struct {
	Visibility Visibility
	Unit       string // only this unit's
	Agent      string // only this agent's (unit/name)
	Limit      int
}

const traceSchema = `
CREATE TABLE IF NOT EXISTS agent_traces (
  id         bigserial PRIMARY KEY,
  at         timestamptz NOT NULL,
  updated    timestamptz NOT NULL,
  unit       text NOT NULL,
  agent      text NOT NULL,
  person     text NOT NULL,
  chat       text NOT NULL DEFAULT '',
  started_by text NOT NULL DEFAULT '',
  shared     boolean NOT NULL DEFAULT false,
  status     text NOT NULL,
  task       text NOT NULL DEFAULT '',
  calls      integer NOT NULL DEFAULT 0,
  steps      jsonb NOT NULL DEFAULT '[]'
);
CREATE INDEX IF NOT EXISTS agent_traces_by_agent ON agent_traces (agent, id);
CREATE INDEX IF NOT EXISTS agent_traces_by_at ON agent_traces (at);
ALTER TABLE agent_traces ADD COLUMN IF NOT EXISTS parent bigint NOT NULL DEFAULT 0;
ALTER TABLE agent_traces ADD COLUMN IF NOT EXISTS chain text NOT NULL DEFAULT '';
CREATE INDEX IF NOT EXISTS agent_traces_by_chain ON agent_traces (chain, id) WHERE chain <> '';
CREATE INDEX IF NOT EXISTS agent_traces_by_parent ON agent_traces (parent) WHERE parent <> 0;
ALTER TABLE agent_traces ADD COLUMN IF NOT EXISTS model text NOT NULL DEFAULT '';
ALTER TABLE agent_traces ADD COLUMN IF NOT EXISTS tokens_in bigint NOT NULL DEFAULT 0;
ALTER TABLE agent_traces ADD COLUMN IF NOT EXISTS tokens_out bigint NOT NULL DEFAULT 0;
ALTER TABLE agent_traces ADD COLUMN IF NOT EXISTS events jsonb;
`

// clip cuts s to at most n bytes, on a rune, saying so.
func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8Start(s[n]) {
		n--
	}
	return s[:n] + " … (cut)"
}

func utf8Start(b byte) bool { return b&0xC0 != 0x80 }

func (p *Postgres) Begin(ctx context.Context, t Trace) int64 {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	now := time.Now().UTC()
	var id int64
	err := p.Pool.QueryRow(ctx, `
INSERT INTO agent_traces (at, updated, unit, agent, person, chat, started_by, shared, status, task, parent, chain, model)
VALUES ($1, $1, $2, $3, $4, $5, $6, $7, 'running', $8, $9, $10, $11) RETURNING id`,
		now, t.Unit, t.Agent, t.Person, t.Chat, t.StartedBy, t.Shared, clip(t.Task, MaxStepText), t.Parent, t.Chain, t.Model).Scan(&id)
	if err != nil {
		return 0
	}
	return id
}

func (p *Postgres) Add(ctx context.Context, id int64, steps ...Step) {
	if id == 0 || len(steps) == 0 {
		return
	}
	for i := range steps {
		steps[i].Text = clip(steps[i].Text, MaxStepText)
		if steps[i].At.IsZero() {
			steps[i].At = time.Now().UTC()
		}
	}
	raw, err := json.Marshal(steps)
	if err != nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	// Past the limit, a trace keeps its first steps and says it was cut.
	p.Pool.Exec(ctx, `
UPDATE agent_traces SET updated = now(),
  steps = CASE WHEN jsonb_array_length(steps) < $2 THEN steps || $3::jsonb ELSE steps END
WHERE id = $1`, id, MaxTraceSteps, string(raw))
}

func (p *Postgres) End(ctx context.Context, id int64, status string, calls int, tokens Tokens) {
	if id == 0 {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	p.Pool.Exec(ctx, `UPDATE agent_traces SET updated = now(), status = $2, calls = $3, tokens_in = $4, tokens_out = $5 WHERE id = $1`, id, status, calls, tokens.In, tokens.Out)
}

// KeepEvents keeps a turn's events (EventKeeper).
func (p *Postgres) KeepEvents(ctx context.Context, id int64, events json.RawMessage) {
	if id == 0 || len(events) == 0 || len(events) > MaxTraceEvents {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	p.Pool.Exec(ctx, `UPDATE agent_traces SET events = $2::jsonb WHERE id = $1`, id, string(events))
}

// traceVisible is the SQL condition for v on agent_traces, from $n on.
func traceVisible(v Visibility, n int) (string, []any) {
	return fmt.Sprintf(`(person = $%d OR (shared AND (unit = ANY($%d) OR ($%d AND unit = '%s'))))`, n, n+1, n+2, PlatformUnit),
		[]any{v.Person, keys(v.Members), v.All}
}

// Traces lists the traces v sees, newest first, without their steps.
func (p *Postgres) Traces(ctx context.Context, q TraceQuery) ([]Trace, error) {
	where, args := traceVisible(q.Visibility, 1)
	if q.Unit != "" {
		args = append(args, q.Unit)
		where += fmt.Sprintf(" AND unit = $%d", len(args))
	}
	if q.Agent != "" {
		args = append(args, q.Agent)
		where += fmt.Sprintf(" AND agent = $%d", len(args))
	}
	limit := q.Limit
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	rows, err := p.Pool.Query(ctx, `
SELECT id, at, updated, unit, agent, person, chat, started_by, shared, status, task, calls, model, tokens_in, tokens_out
FROM agent_traces WHERE `+where+fmt.Sprintf(" ORDER BY id DESC LIMIT %d", limit), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Trace{}
	for rows.Next() {
		var t Trace
		if err := rows.Scan(&t.ID, &t.At, &t.Updated, &t.Unit, &t.Agent, &t.Person, &t.Chat, &t.StartedBy, &t.Shared, &t.Status, &t.Task, &t.Calls, &t.Model, &t.Tokens.In, &t.Tokens.Out); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// Trace returns one trace with its steps, if v sees it.
func (p *Postgres) Trace(ctx context.Context, id int64, v Visibility) (Trace, bool, error) {
	where, args := traceVisible(v, 2)
	var t Trace
	var raw []byte
	err := p.Pool.QueryRow(ctx, `
SELECT id, at, updated, unit, agent, person, chat, started_by, shared, status, task, calls, model, tokens_in, tokens_out, steps
FROM agent_traces WHERE id = $1 AND `+where, append([]any{id}, args...)...).
		Scan(&t.ID, &t.At, &t.Updated, &t.Unit, &t.Agent, &t.Person, &t.Chat, &t.StartedBy, &t.Shared, &t.Status, &t.Task, &t.Calls, &t.Model, &t.Tokens.In, &t.Tokens.Out, &raw)
	if errors.Is(err, pgx.ErrNoRows) {
		return t, false, nil
	}
	if err != nil {
		return t, false, err
	}
	if err := json.Unmarshal(raw, &t.Steps); err != nil {
		return t, false, err
	}
	return t, true, nil
}

// Run is one run of a chain: its first turn (a routine's, or the lead's the
// commander asked) and every turn that followed
// from it (the agents it asked, and they asked; its going on after a
// person's answer), in the order they began, with their steps.
type Run struct {
	Turns []Trace `json:"turns"` // Turns[0] is the first
}

// RunQuery lists the runs of a chain.
type RunQuery struct {
	Visibility Visibility
	Chain      string // the chain's name
	Unit       string // only its runs in this unit; "" for all v sees
	Since      time.Time
	Limit      int // runs, 10 by default, at most 30
}

// MaxRunTurns is how many turns of one run Runs gives at most.
const MaxRunTurns = 40

// Runs lists the runs of a chain that v sees, newest first: a run whose
// first turn v sees, with those of its turns v sees too.
func (p *Postgres) Runs(ctx context.Context, q RunQuery) ([]Run, error) {
	where, args := traceVisible(q.Visibility, 1)
	args = append(args, q.Chain)
	// A run's first turn follows the chain, and the turn that asked it (the
	// commander's, which picked the chain) does not.
	where += fmt.Sprintf(" AND chain = $%d AND NOT EXISTS (SELECT 1 FROM agent_traces up WHERE up.id = agent_traces.parent AND up.chain = agent_traces.chain)", len(args))
	if q.Unit != "" {
		args = append(args, q.Unit)
		where += fmt.Sprintf(" AND unit = $%d", len(args))
	}
	if !q.Since.IsZero() {
		args = append(args, q.Since)
		where += fmt.Sprintf(" AND at >= $%d", len(args))
	}
	limit := q.Limit
	if limit <= 0 {
		limit = 10
	}
	if limit > 30 {
		limit = 30
	}
	// Every turn of the runs, by the turn it came from; then those v sees.
	tree, targs := traceVisible(q.Visibility, len(args)+1)
	rows, err := p.Pool.Query(ctx, `
WITH RECURSIVE firsts AS (
  SELECT id FROM agent_traces WHERE `+where+fmt.Sprintf(` ORDER BY id DESC LIMIT %d
), turns AS (
  SELECT id, id AS run, 0 AS depth FROM firsts
  UNION ALL
  SELECT t.id, turns.run, turns.depth + 1 FROM agent_traces t JOIN turns ON t.parent = turns.id WHERE turns.depth < 10
)
SELECT turns.run, a.id, a.at, a.updated, a.unit, a.agent, a.person, a.chat, a.started_by, a.shared, a.status, a.task, a.calls, a.parent, a.chain, a.model, a.tokens_in, a.tokens_out, a.steps
FROM turns JOIN agent_traces a ON a.id = turns.id
WHERE (turns.id = turns.run OR `, limit)+tree+`)
ORDER BY turns.run DESC, a.id`, append(args, targs...)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Run
	for rows.Next() {
		var run int64
		var t Trace
		var raw []byte
		if err := rows.Scan(&run, &t.ID, &t.At, &t.Updated, &t.Unit, &t.Agent, &t.Person, &t.Chat, &t.StartedBy, &t.Shared, &t.Status, &t.Task, &t.Calls, &t.Parent, &t.Chain, &t.Model, &t.Tokens.In, &t.Tokens.Out, &raw); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(raw, &t.Steps); err != nil {
			return nil, err
		}
		if len(out) == 0 || out[len(out)-1].Turns[0].ID != run {
			out = append(out, Run{})
		}
		if r := &out[len(out)-1]; len(r.Turns) < MaxRunTurns {
			r.Turns = append(r.Turns, t)
		}
	}
	return out, rows.Err()
}

func (l *Lazy) Runs(ctx context.Context, q RunQuery) ([]Run, error) {
	pg, err := l.get(ctx)
	if err != nil {
		return nil, err
	}
	return pg.Runs(ctx, q)
}

// PruneTraces deletes traces older than KeepTraces.
func (p *Postgres) PruneTraces(ctx context.Context) {
	p.Pool.Exec(ctx, `DELETE FROM agent_traces WHERE at < $1`, time.Now().Add(-KeepTraces))
}

// The traces through Lazy: recorded only while the database answers; a
// trace is a help to look into a turn, not a record to keep at any cost.

func (l *Lazy) Begin(ctx context.Context, t Trace) int64 {
	pg, err := l.get(context.WithoutCancel(ctx))
	if err != nil {
		return 0
	}
	return pg.Begin(ctx, t)
}

func (l *Lazy) Add(ctx context.Context, id int64, steps ...Step) {
	if id == 0 {
		return
	}
	if pg, err := l.get(context.WithoutCancel(ctx)); err == nil {
		pg.Add(ctx, id, steps...)
	}
}

func (l *Lazy) End(ctx context.Context, id int64, status string, calls int, tokens Tokens) {
	if id == 0 {
		return
	}
	if pg, err := l.get(context.WithoutCancel(ctx)); err == nil {
		pg.End(ctx, id, status, calls, tokens)
	}
}

func (l *Lazy) KeepEvents(ctx context.Context, id int64, events json.RawMessage) {
	if id == 0 {
		return
	}
	if pg, err := l.get(context.WithoutCancel(ctx)); err == nil {
		pg.KeepEvents(ctx, id, events)
	}
}

func (l *Lazy) Traces(ctx context.Context, q TraceQuery) ([]Trace, error) {
	pg, err := l.get(ctx)
	if err != nil {
		return nil, err
	}
	return pg.Traces(ctx, q)
}

func (l *Lazy) Trace(ctx context.Context, id int64, v Visibility) (Trace, bool, error) {
	pg, err := l.get(ctx)
	if err != nil {
		return Trace{}, false, err
	}
	return pg.Trace(ctx, id, v)
}

// Interrupted ends the turns begun before the agent service started (at
// started) and still running, as failed with why (their events in the feed
// stay as they are, as events never change): the service stopped while they ran (a restart,
// a deploy) and nothing finishes them now. Turns begun since are its own.
// It gives back the turns ended, for the agent service to tell their
// people.
func (p *Postgres) Interrupted(ctx context.Context, started time.Time, why string) ([]Trace, error) {
	step, err := json.Marshal([]Step{{Kind: "error", Text: why, At: time.Now().UTC()}})
	if err != nil {
		return nil, err
	}
	rows, err := p.Pool.Query(ctx, `
UPDATE agent_traces SET updated = now(), status = 'failed', steps = steps || $1::jsonb
WHERE status = 'running' AND at < $2
RETURNING id, at, unit, agent, person, chat, started_by, shared, task`, string(step), started)
	if err != nil {
		return nil, err
	}
	var out []Trace
	for rows.Next() {
		var t Trace
		if err := rows.Scan(&t.ID, &t.At, &t.Unit, &t.Agent, &t.Person, &t.Chat, &t.StartedBy, &t.Shared, &t.Task); err != nil {
			rows.Close()
			return nil, err
		}
		t.Status = StatusFailed
		out = append(out, t)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	// Their events in the feed stay as they were: an event never changes.
	// The agent service records that each was cut off (KindInterrupted).
	return out, nil
}

func (l *Lazy) Interrupted(ctx context.Context, started time.Time, why string) ([]Trace, error) {
	pg, err := l.get(ctx)
	if err != nil {
		return nil, err
	}
	return pg.Interrupted(ctx, started, why)
}
