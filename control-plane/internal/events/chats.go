package events

import (
	"context"
	"errors"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"

	"garrison/control-plane/internal/textcut"
)

// Chat is a person's conversation with one agent, in the app: private,
// only theirs. What the agent does there shows to others as what it
// changes (pull requests, the feed), not as the conversation.
type Chat struct {
	ID      int64     `json:"id"`
	Person  string    `json:"person"`
	Agent   string    `json:"agent"` // the instance: <unit>/<agent>
	Title   string    `json:"title"` // the person's first message, cut
	At      time.Time `json:"at"`
	Updated time.Time `json:"updated"`
	// Working: the agent is answering now.
	Working bool `json:"working"`
	// Unread: the agent wrote since the person last opened the chat.
	Unread bool `json:"unread"`
}

// Chat message roles.
const (
	ChatPerson = "person"
	ChatAgent  = "agent"
)

// ChatMessage is one message of a chat: the person's, or the agent's
// answer with the steps it took (its tool calls, one per line).
type ChatMessage struct {
	ID    int64     `json:"id"`
	Chat  int64     `json:"chat"`
	Role  string    `json:"role"`
	Text  string    `json:"text"`
	Steps string    `json:"steps,omitempty"`
	At    time.Time `json:"at"`
	// Pictures the person sent with it.
	Pictures []PictureOf `json:"pictures,omitempty"`
}

// ChatTitleLength is how much of the first message names a chat.
const ChatTitleLength = 80

// chatTitle is a chat's title from its first message: its first line,
// cut at a word.
func chatTitle(text string) string {
	t := strings.TrimSpace(text)
	if t == "" {
		return "A picture"
	}
	if i := strings.IndexByte(t, '\n'); i >= 0 {
		t = strings.TrimSpace(t[:i])
	}
	if len(t) <= ChatTitleLength {
		return t
	}
	cut := t[:ChatTitleLength]
	for len(cut) > 0 && !utf8Start(t[len(cut)]) {
		cut = cut[:len(cut)-1]
	}
	if i := strings.LastIndexByte(cut, ' '); i > ChatTitleLength/2 {
		cut = cut[:i]
	}
	return cut + "…"
}

// Chats keeps people's chats with agents.
type Chats interface {
	// MakeChat starts a chat of c.Person with c.Agent; its ID.
	MakeChat(ctx context.Context, c Chat) (int64, error)
	// PersonChats are person's chats, the latest first: with agent, or
	// with every agent when agent is empty.
	PersonChats(ctx context.Context, person, agent string) ([]Chat, error)
	// ChatOf is chat id, if it is person's.
	ChatOf(ctx context.Context, id int64, person string) (Chat, bool, error)
	// ChatByID is chat id, whoever's it is: for the agent service, which
	// posts into it.
	ChatByID(ctx context.Context, id int64) (Chat, bool, error)
	// ChatMessages are a chat's messages, the oldest first.
	ChatMessages(ctx context.Context, id int64) ([]ChatMessage, error)
	// AddChatMessage adds m to its chat; the person's first names the chat.
	AddChatMessage(ctx context.Context, m ChatMessage) (int64, error)
	// AddChatPicture keeps a picture with its message; its ID. ChatPicture
	// is one in a chat of person's; PictureSays keeps what is on it.
	AddChatPicture(ctx context.Context, p ChatPicture) (string, error)
	ChatPicture(ctx context.Context, id, person string) (ChatPicture, bool, error)
	PictureSays(ctx context.Context, id, says string) error
	// SetChatWorking says whether the agent is answering in chat id.
	SetChatWorking(ctx context.Context, id int64, working bool) error
	// ReadChat says the person opened chat id: what the agent wrote is read.
	ReadChat(ctx context.Context, id int64) error
	// StopChats marks every chat as not answering: at the agent service's
	// start, the turns that ran are gone.
	StopChats(ctx context.Context) error
}

const chatSchema = `
CREATE TABLE IF NOT EXISTS chats (
  id      bigserial PRIMARY KEY,
  person  text NOT NULL,
  agent   text NOT NULL,
  title   text NOT NULL DEFAULT '',
  at      timestamptz NOT NULL,
  updated timestamptz NOT NULL,
  working boolean NOT NULL DEFAULT false
);
CREATE INDEX IF NOT EXISTS chats_person ON chats (person, updated DESC);
ALTER TABLE chats ADD COLUMN IF NOT EXISTS unread boolean NOT NULL DEFAULT false;
CREATE TABLE IF NOT EXISTS chat_messages (
  id    bigserial PRIMARY KEY,
  chat  bigint NOT NULL REFERENCES chats (id) ON DELETE CASCADE,
  role  text NOT NULL,
  text  text NOT NULL,
  steps text NOT NULL DEFAULT '',
  at    timestamptz NOT NULL
);
CREATE INDEX IF NOT EXISTS chat_messages_chat ON chat_messages (chat, id);
` + pictureSchema

const chatColumns = `id, person, agent, title, at, updated, working, unread`

// chatTextLimit is the most of one message kept, and chatStepsLimit of
// its steps.
const (
	chatTextLimit  = 256 << 10
	chatStepsLimit = 64 << 10
)

func scanChat(row pgx.Row) (Chat, error) {
	var c Chat
	err := row.Scan(&c.ID, &c.Person, &c.Agent, &c.Title, &c.At, &c.Updated, &c.Working, &c.Unread)
	return c, err
}

func (p *Postgres) MakeChat(ctx context.Context, c Chat) (int64, error) {
	var id int64
	now := time.Now().UTC()
	err := p.Pool.QueryRow(ctx, `INSERT INTO chats (person, agent, title, at, updated) VALUES ($1, $2, $3, $4, $4) RETURNING id`,
		c.Person, c.Agent, textcut.Clean(c.Title), now).Scan(&id)
	return id, err
}

func (p *Postgres) PersonChats(ctx context.Context, person, agent string) ([]Chat, error) {
	rows, err := p.Pool.Query(ctx, `SELECT `+chatColumns+` FROM chats
WHERE person = $1 AND ($2 = '' OR agent = $2) ORDER BY updated DESC, id DESC LIMIT 100`, person, agent)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Chat
	for rows.Next() {
		c, err := scanChat(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func (p *Postgres) ChatOf(ctx context.Context, id int64, person string) (Chat, bool, error) {
	c, err := scanChat(p.Pool.QueryRow(ctx, `SELECT `+chatColumns+` FROM chats WHERE id = $1 AND person = $2`, id, person))
	if errors.Is(err, pgx.ErrNoRows) {
		return Chat{}, false, nil
	}
	return c, err == nil, err
}

func (p *Postgres) ChatByID(ctx context.Context, id int64) (Chat, bool, error) {
	c, err := scanChat(p.Pool.QueryRow(ctx, `SELECT `+chatColumns+` FROM chats WHERE id = $1`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return Chat{}, false, nil
	}
	return c, err == nil, err
}

func (p *Postgres) ChatMessages(ctx context.Context, id int64) ([]ChatMessage, error) {
	rows, err := p.Pool.Query(ctx, `SELECT id, chat, role, text, steps, at FROM chat_messages WHERE chat = $1 ORDER BY id`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ChatMessage
	for rows.Next() {
		var m ChatMessage
		if err := rows.Scan(&m.ID, &m.Chat, &m.Role, &m.Text, &m.Steps, &m.At); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows.Close()
	return out, p.withPictures(ctx, id, out)
}

func (p *Postgres) AddChatMessage(ctx context.Context, m ChatMessage) (int64, error) {
	var id int64
	now := time.Now().UTC()
	tx, err := p.Pool.Begin(ctx)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback(ctx)
	if err := tx.QueryRow(ctx, `INSERT INTO chat_messages (chat, role, text, steps, at) VALUES ($1, $2, $3, $4, $5) RETURNING id`,
		m.Chat, m.Role, clip(textcut.Clean(m.Text), chatTextLimit), clip(textcut.Clean(m.Steps), chatStepsLimit), now).Scan(&id); err != nil {
		return 0, err
	}
	title := ""
	if m.Role == ChatPerson {
		title = chatTitle(textcut.Clean(m.Text))
	}
	if _, err := tx.Exec(ctx, `UPDATE chats SET updated = $2, title = CASE WHEN title = '' THEN $3 ELSE title END, unread = unread OR $4 WHERE id = $1`,
		m.Chat, now, title, m.Role == ChatAgent); err != nil {
		return 0, err
	}
	return id, tx.Commit(ctx)
}

func (p *Postgres) SetChatWorking(ctx context.Context, id int64, working bool) error {
	_, err := p.Pool.Exec(ctx, `UPDATE chats SET working = $2 WHERE id = $1`, id, working)
	return err
}

func (p *Postgres) ReadChat(ctx context.Context, id int64) error {
	_, err := p.Pool.Exec(ctx, `UPDATE chats SET unread = false WHERE id = $1 AND unread`, id)
	return err
}

func (p *Postgres) StopChats(ctx context.Context) error {
	_, err := p.Pool.Exec(ctx, `UPDATE chats SET working = false WHERE working`)
	return err
}

func (l *Lazy) MakeChat(ctx context.Context, c Chat) (int64, error) {
	pg, err := l.get(ctx)
	if err != nil {
		return 0, err
	}
	return pg.MakeChat(ctx, c)
}

func (l *Lazy) PersonChats(ctx context.Context, person, agent string) ([]Chat, error) {
	pg, err := l.get(ctx)
	if err != nil {
		return nil, err
	}
	return pg.PersonChats(ctx, person, agent)
}

func (l *Lazy) ChatOf(ctx context.Context, id int64, person string) (Chat, bool, error) {
	pg, err := l.get(ctx)
	if err != nil {
		return Chat{}, false, err
	}
	return pg.ChatOf(ctx, id, person)
}

func (l *Lazy) ChatByID(ctx context.Context, id int64) (Chat, bool, error) {
	pg, err := l.get(ctx)
	if err != nil {
		return Chat{}, false, err
	}
	return pg.ChatByID(ctx, id)
}

func (l *Lazy) ChatMessages(ctx context.Context, id int64) ([]ChatMessage, error) {
	pg, err := l.get(ctx)
	if err != nil {
		return nil, err
	}
	return pg.ChatMessages(ctx, id)
}

func (l *Lazy) AddChatMessage(ctx context.Context, m ChatMessage) (int64, error) {
	pg, err := l.get(ctx)
	if err != nil {
		return 0, err
	}
	return pg.AddChatMessage(ctx, m)
}

func (l *Lazy) ReadChat(ctx context.Context, id int64) error {
	pg, err := l.get(ctx)
	if err != nil {
		return err
	}
	return pg.ReadChat(ctx, id)
}

func (l *Lazy) SetChatWorking(ctx context.Context, id int64, working bool) error {
	pg, err := l.get(ctx)
	if err != nil {
		return err
	}
	return pg.SetChatWorking(ctx, id, working)
}

func (l *Lazy) StopChats(ctx context.Context) error {
	pg, err := l.get(ctx)
	if err != nil {
		return err
	}
	return pg.StopChats(ctx)
}

// MemoryChats keeps chats in memory, for tests.
type MemoryChats struct {
	mu       sync.Mutex
	chats    []Chat
	messages []ChatMessage
	pictures []ChatPicture
}

func (m *MemoryChats) MakeChat(_ context.Context, c Chat) (int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	c.ID = int64(len(m.chats) + 1)
	c.At, c.Updated = time.Now(), time.Now()
	m.chats = append(m.chats, c)
	return c.ID, nil
}

func (m *MemoryChats) PersonChats(_ context.Context, person, agent string) ([]Chat, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []Chat
	for i := len(m.chats) - 1; i >= 0; i-- {
		if c := m.chats[i]; c.Person == person && (agent == "" || c.Agent == agent) {
			out = append(out, c)
		}
	}
	// As Postgres: the latest talked in first.
	sort.SliceStable(out, func(i, j int) bool { return out[i].Updated.After(out[j].Updated) })
	return out, nil
}

func (m *MemoryChats) ChatOf(_ context.Context, id int64, person string) (Chat, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, c := range m.chats {
		if c.ID == id && c.Person == person {
			return c, true, nil
		}
	}
	return Chat{}, false, nil
}

func (m *MemoryChats) ChatByID(_ context.Context, id int64) (Chat, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, c := range m.chats {
		if c.ID == id {
			return c, true, nil
		}
	}
	return Chat{}, false, nil
}

func (m *MemoryChats) ChatMessages(_ context.Context, id int64) ([]ChatMessage, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []ChatMessage
	for _, msg := range m.messages {
		if msg.Chat == id {
			for _, p := range m.pictures {
				if p.Message == msg.ID {
					msg.Pictures = append(msg.Pictures, PictureOf{p.ID, p.Says})
				}
			}
			out = append(out, msg)
		}
	}
	return out, nil
}

func (m *MemoryChats) AddChatMessage(_ context.Context, msg ChatMessage) (int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	msg.ID = int64(len(m.messages) + 1)
	msg.At = time.Now()
	m.messages = append(m.messages, msg)
	for i := range m.chats {
		if m.chats[i].ID == msg.Chat {
			m.chats[i].Updated = msg.At
			m.chats[i].Unread = m.chats[i].Unread || msg.Role == ChatAgent
			if m.chats[i].Title == "" && msg.Role == ChatPerson {
				m.chats[i].Title = chatTitle(msg.Text)
			}
		}
	}
	return msg.ID, nil
}

func (m *MemoryChats) ReadChat(_ context.Context, id int64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i := range m.chats {
		if m.chats[i].ID == id {
			m.chats[i].Unread = false
		}
	}
	return nil
}

func (m *MemoryChats) SetChatWorking(_ context.Context, id int64, working bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i := range m.chats {
		if m.chats[i].ID == id {
			m.chats[i].Working = working
		}
	}
	return nil
}

func (m *MemoryChats) StopChats(context.Context) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i := range m.chats {
		m.chats[i].Working = false
	}
	return nil
}
