package agentapi

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"garrison/control-plane/internal/events"
	"garrison/control-plane/internal/gateway"
)

// AppPoster posts what no message waits for into the app, instead of Open
// WebUI's channels: what an agent says to one person (a routine's question,
// a follow-up, its answer after their reply) goes into that person's own
// chat with the agent, where they answer it; what it says to the unit (a
// routine's report, a brief) goes into the unit's feed. A "channel" is then
// a chat, "app:<id>", and a thread is that chat.
type AppPoster struct {
	Chats  events.Chats
	Events events.Recorder // nil: unit posts are dropped
	Domain string
}

// AppChannel is the channel of the app's chat id: "app:<id>".
func AppChannel(id int64) string { return AppChatPrefix + strconv.FormatInt(id, 10) }

// appChannelID is the chat of an "app:<id>" channel.
func appChannelID(channel string) (int64, bool) {
	s, ok := strings.CutPrefix(channel, AppChatPrefix)
	if !ok {
		return 0, false
	}
	id, err := strconv.ParseInt(s, 10, 64)
	return id, err == nil && id > 0
}

// Post writes p: into its chat (p.Channel "app:<id>"), into a new chat of
// the person it mentions with the agent, or else into the unit's feed.
func (a *AppPoster) Post(ctx context.Context, p gateway.Post) (gateway.Posted, error) {
	if id, ok := appChannelID(p.Channel); ok {
		mid, err := a.Chats.AddChatMessage(ctx, events.ChatMessage{Chat: id, Role: events.ChatAgent, Text: p.Text})
		return gateway.Posted{ID: strconv.FormatInt(mid, 10), Channel: p.Channel, User: p.Mention}, err
	}
	if p.Channel != "" {
		return gateway.Posted{}, fmt.Errorf("no such chat: %s", p.Channel)
	}
	if p.Mention != "" {
		id, err := a.personChat(ctx, p)
		if err != nil {
			return gateway.Posted{}, err
		}
		mid, err := a.Chats.AddChatMessage(ctx, events.ChatMessage{Chat: id, Role: events.ChatAgent, Text: p.Text})
		return gateway.Posted{ID: strconv.FormatInt(mid, 10), Channel: AppChannel(id), User: p.Mention}, err
	}
	unit, _, _ := strings.Cut(p.Agent, "/")
	if a.Events != nil {
		title := firstLine(strings.TrimSpace(p.Text))
		if len(title) > 200 {
			title = title[:200] + "…"
		}
		a.Events.Record(ctx, events.Event{Source: events.SourceAgents, Kind: events.KindPost, Status: events.StatusOK,
			Unit: unit, Audience: events.AudienceMembers, Agent: p.Agent, StartedBy: "agent " + p.Agent,
			Title: fmt.Sprintf("%s: %s", p.Agent, title), Detail: p.Text})
	}
	return gateway.Posted{Channel: "feed:" + unit}, nil
}

// personChat is where p goes for the person it mentions: their latest chat
// with the agent, or a new one when p is Fresh or they have none.
func (a *AppPoster) personChat(ctx context.Context, p gateway.Post) (int64, error) {
	if !p.Fresh {
		if chats, err := a.Chats.PersonChats(ctx, p.Mention, p.Agent); err == nil && len(chats) > 0 {
			return chats[0].ID, nil
		}
	}
	return a.Chats.MakeChat(ctx, events.Chat{Person: p.Mention, Agent: p.Agent, Title: postTitle(p.Agent, p.Text)})
}

// Thread is the chat of an "app:<id>" channel after message, as a thread:
// what its person said is theirs (User: the person).
func (a *AppPoster) Thread(ctx context.Context, channel, message string) ([]gateway.ThreadMessage, error) {
	id, ok := appChannelID(channel)
	if !ok {
		return nil, fmt.Errorf("no such chat: %s", channel)
	}
	ms, err := a.Chats.ChatMessages(ctx, id)
	if err != nil {
		return nil, err
	}
	chat, _, err := a.Chats.ChatByID(ctx, id)
	if err != nil {
		return nil, err
	}
	out := make([]gateway.ThreadMessage, 0, len(ms))
	for _, m := range ms {
		t := gateway.ThreadMessage{ID: strconv.FormatInt(m.ID, 10), Content: m.Text, At: m.At.UnixNano()}
		if m.Role == events.ChatPerson {
			t.User = chat.Person
		}
		out = append(out, t)
	}
	return out, nil
}

// Channel: the app has no channels of units.
func (a *AppPoster) Channel(ctx context.Context, id string) (gateway.ChannelInfo, error) {
	return gateway.ChannelInfo{}, errors.New("the app has no channels")
}

// UnitChannel is the unit's page in the app, where its people talk to its
// agents.
func (a *AppPoster) UnitChannel(ctx context.Context, unit string) (string, error) {
	return fmt.Sprintf("https://app.%s/u/%s", a.Domain, unit), nil
}

// postTitle names a chat an agent starts: its first line, short.
func postTitle(agent, text string) string {
	t := firstLine(strings.TrimSpace(text))
	if len(t) > 80 {
		t = t[:80] + "…"
	}
	if t == "" {
		return "From " + agent
	}
	return t
}
