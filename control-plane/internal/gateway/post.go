package gateway

// Post is what an agent says that no person's message waits for: a
// routine's report or question, a follow-up on a change, an answer it was
// asked for in the background. The agent service puts it into the app
// (agentapi.AppPoster): into a person's chat with the agent, or the unit's
// feed.
type Post struct {
	Agent   string `json:"agent"`   // <unit>/<agent>
	Channel string `json:"channel"` // the chat it goes into, "app:<id>"; empty: by Mention, else the unit's feed
	Text    string `json:"text"`
	// Parent, if set, is the message it answers, in Channel.
	Parent string `json:"parent,omitempty"`
	// Mention, if set, is the person it is for: it goes into their chat
	// with the agent.
	Mention string `json:"mention,omitempty"`
	// Fresh starts a chat of its own with the person it mentions (a
	// question waiting for their answer); else it goes on in their latest
	// chat with the agent.
	Fresh bool `json:"fresh,omitempty"`
}

// Posted is where a post went: its message, in its chat, and the person it
// was for.
type Posted struct {
	ID      string `json:"id"`
	Channel string `json:"channel"`
	User    string `json:"user,omitempty"`
}

// ThreadMessage is a message after a post, in its chat.
type ThreadMessage struct {
	ID      string `json:"id"`
	User    string `json:"user"` // the person who wrote it; "" for the agent
	Content string `json:"content"`
	At      int64  `json:"at"` // nanoseconds since 1970
}

// ChannelInfo is what a chat is to the platform: whose unit's.
type ChannelInfo struct {
	Unit string `json:"unit"` // empty: not a unit's
	// Members: only the unit's people read it.
	Members bool `json:"members"`
}
