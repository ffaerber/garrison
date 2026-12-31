package events

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
)

// Pictures a person sent in a chat: photos, small enough to show and to be
// looked at by a model, without what a phone writes into them (where and
// when). They go with their chat.

// ChatPicture is one of them. ID is random, so knowing it is being told.
type ChatPicture struct {
	ID      string
	Chat    int64
	Message int64
	JPEG    []byte
	Says    string // what the model that sees said is on it; "" until it looked
}

// PictureOf is a picture as a message names it.
type PictureOf struct {
	ID   string `json:"id"`
	Says string `json:"says,omitempty"`
}

const pictureSchema = `
CREATE TABLE IF NOT EXISTS chat_pictures (
  id      text PRIMARY KEY,
  chat    bigint NOT NULL REFERENCES chats (id) ON DELETE CASCADE,
  message bigint NOT NULL REFERENCES chat_messages (id) ON DELETE CASCADE,
  n       bigserial,
  jpeg    bytea NOT NULL,
  says    text NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS chat_pictures_chat ON chat_pictures (chat, n);
`

// AddChatPicture keeps p with its message; its ID.
func (p *Postgres) AddChatPicture(ctx context.Context, pic ChatPicture) (string, error) {
	pic.ID = newShotID()
	_, err := p.Pool.Exec(ctx, `INSERT INTO chat_pictures (id, chat, message, jpeg) VALUES ($1, $2, $3, $4)`, pic.ID, pic.Chat, pic.Message, pic.JPEG)
	return pic.ID, err
}

// ChatPicture is the picture id, if it is in a chat of person's.
func (p *Postgres) ChatPicture(ctx context.Context, id, person string) (ChatPicture, bool, error) {
	var pic ChatPicture
	err := p.Pool.QueryRow(ctx, `SELECT p.id, p.chat, p.message, p.jpeg, p.says FROM chat_pictures p JOIN chats c ON c.id = p.chat WHERE p.id = $1 AND c.person = $2`, id, person).
		Scan(&pic.ID, &pic.Chat, &pic.Message, &pic.JPEG, &pic.Says)
	if errors.Is(err, pgx.ErrNoRows) {
		return ChatPicture{}, false, nil
	}
	return pic, err == nil, err
}

// PictureSays keeps what is on the picture id.
func (p *Postgres) PictureSays(ctx context.Context, id, says string) error {
	_, err := p.Pool.Exec(ctx, `UPDATE chat_pictures SET says = $2 WHERE id = $1`, id, clip(says, 8000))
	return err
}

// withPictures names in msgs, a chat's, the pictures each has.
func (p *Postgres) withPictures(ctx context.Context, chat int64, msgs []ChatMessage) error {
	rows, err := p.Pool.Query(ctx, `SELECT message, id, says FROM chat_pictures WHERE chat = $1 ORDER BY n`, chat)
	if err != nil {
		return err
	}
	defer rows.Close()
	at := map[int64]int{}
	for i, m := range msgs {
		at[m.ID] = i
	}
	for rows.Next() {
		var message int64
		var o PictureOf
		if err := rows.Scan(&message, &o.ID, &o.Says); err != nil {
			return err
		}
		if i, ok := at[message]; ok {
			msgs[i].Pictures = append(msgs[i].Pictures, o)
		}
	}
	return rows.Err()
}

func (l *Lazy) AddChatPicture(ctx context.Context, pic ChatPicture) (string, error) {
	pg, err := l.get(ctx)
	if err != nil {
		return "", err
	}
	return pg.AddChatPicture(ctx, pic)
}

func (l *Lazy) ChatPicture(ctx context.Context, id, person string) (ChatPicture, bool, error) {
	pg, err := l.get(ctx)
	if err != nil {
		return ChatPicture{}, false, err
	}
	return pg.ChatPicture(ctx, id, person)
}

func (l *Lazy) PictureSays(ctx context.Context, id, says string) error {
	pg, err := l.get(ctx)
	if err != nil {
		return err
	}
	return pg.PictureSays(ctx, id, says)
}

func (m *MemoryChats) AddChatPicture(_ context.Context, pic ChatPicture) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	pic.ID = newShotID()
	m.pictures = append(m.pictures, pic)
	return pic.ID, nil
}

func (m *MemoryChats) ChatPicture(_ context.Context, id, person string) (ChatPicture, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, p := range m.pictures {
		for _, c := range m.chats {
			if p.ID == id && c.ID == p.Chat && c.Person == person {
				return p, true, nil
			}
		}
	}
	return ChatPicture{}, false, nil
}

func (m *MemoryChats) PictureSays(_ context.Context, id, says string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i := range m.pictures {
		if m.pictures[i].ID == id {
			m.pictures[i].Says = says
		}
	}
	return nil
}
