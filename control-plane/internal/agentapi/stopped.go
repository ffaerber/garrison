package agentapi

import (
	"encoding/json"
	"regexp"
	"strings"
)

// llmStatus finds a provider's status in an LLM error ("llm: 503 Service
// Unavailable: ..."), and askedTimes how often it was asked.
var (
	llmStatus  = regexp.MustCompile(`llm: (\d{3}(?: [A-Za-z][A-Za-z ]*[A-Za-z])?):`)
	askedTimes = regexp.MustCompile(`\(asked (\d+) times\)`)
)

// stoppedText is what a person reads when an agent's turn ended in err.
// A provider's failure reaches here wrapped in layers of JSON (the
// provider's, the agent service's answer to the sandbox, Pi's): the person
// reads the provider's own words, its status and what to do, not those.
func stoppedText(err error) string {
	msg := err.Error()
	if !strings.Contains(msg, "llm: ") {
		return "The agent stopped: " + strings.TrimPrefix(msg, "pi: ")
	}
	status, times := "", ""
	if m := llmStatus.FindStringSubmatch(msg); m != nil {
		status = m[1]
	}
	if m := askedTimes.FindStringSubmatch(msg); m != nil {
		times = m[1]
	}
	words := innermost(msg)
	var b strings.Builder
	b.WriteString("The agent stopped: its AI model's provider did not answer")
	if status != "" {
		b.WriteString(" (" + status)
		if times != "" {
			b.WriteString(", asked " + times + " times")
		}
		b.WriteString(")")
	}
	if words != "" {
		b.WriteString(": " + words)
	}
	b.WriteString(". Nothing more was done. Ask again later; if it goes on, a root admin can give the agent another model on the Models page.")
	return b.String()
}

// innermost is the message deepest in the JSON layers of msg, without a
// prefix of its own ("llm: 503 ...: "); "" if msg holds none.
func innermost(msg string) string {
	found := ""
	for range 6 {
		i := strings.Index(msg, "{")
		if i < 0 {
			break
		}
		var v map[string]any
		// A decoder reads the first value and leaves what follows it.
		if json.NewDecoder(strings.NewReader(msg[i:])).Decode(&v) != nil {
			break
		}
		inner := messageOf(v)
		if inner == "" {
			break
		}
		found, msg = inner, inner
	}
	if i := strings.Index(found, "{"); i >= 0 {
		found = found[:i]
	}
	found = strings.TrimRight(strings.TrimSpace(found), ":.")
	if m := llmStatus.FindStringIndex(found); m != nil && m[0] == 0 {
		found = strings.TrimSpace(found[m[1]:])
	}
	return found
}

// messageOf is the message of an error answer: {"message": ...} or
// {"error": {"message": ...}} or {"error": "..."}.
func messageOf(v map[string]any) string {
	if s, ok := v["message"].(string); ok {
		return s
	}
	switch e := v["error"].(type) {
	case string:
		return e
	case map[string]any:
		if s, ok := e["message"].(string); ok {
			return s
		}
	}
	return ""
}
