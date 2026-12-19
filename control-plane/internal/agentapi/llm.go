package agentapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"
)

// LLM is an OpenAI-compatible chat completions API. Only the agent service
// holds its key; the app and the agents' sandboxes never see it.
type LLM struct {
	URL     string // e.g. https://ollama.com/v1
	Key     string
	KeyFile string // read on each request when Key is empty: it may be filled in by hand
	HTTP    *http.Client
}

func (l *LLM) key() string {
	if l.Key != "" || l.KeyFile == "" {
		return l.Key
	}
	b, _ := os.ReadFile(l.KeyFile)
	return strings.TrimSpace(string(b))
}

// Message is one chat message, as the OpenAI API has it.
type Message struct {
	Role       string     `json:"role"`
	Content    any        `json:"content"` // a string, or parts (text, images)
	ToolCalls  []ToolCall `json:"tool_calls,omitempty"`
	ToolCallID string     `json:"tool_call_id,omitempty"`
}

// Text is a message's text, also of a message in parts.
func (m Message) Text() string {
	switch c := m.Content.(type) {
	case string:
		return c
	case []any:
		var b strings.Builder
		for _, p := range c {
			if part, ok := p.(map[string]any); ok && part["type"] == "text" {
				s, _ := part["text"].(string)
				b.WriteString(s)
			}
		}
		return b.String()
	}
	return ""
}

type ToolCall struct {
	ID       string `json:"id"`
	Type     string `json:"type"`
	Function struct {
		Name      string `json:"name"`
		Arguments string `json:"arguments"`
	} `json:"function"`
}

// Tool is a function the model may call.
type Tool struct {
	Type     string `json:"type"` // function
	Function struct {
		Name        string         `json:"name"`
		Description string         `json:"description"`
		Parameters  map[string]any `json:"parameters"`
	} `json:"function"`
}

func (l *LLM) client() *http.Client {
	if l.HTTP != nil {
		return l.HTTP
	}
	return &http.Client{Timeout: 5 * time.Minute}
}

// ErrNoProvider: Garrison has no LLM yet, before its setup is complete.
var ErrNoProvider = errors.New("Garrison has no AI provider yet: a root admin completes the setup first, with the link the installer printed (/etc/garrison/setup-link on the machine)")

// llmRetries are the waits before asking again after a provider failed for
// a moment (a 429, a 5xx, no connection): a request is sent up to
// len(llmRetries)+1 times. Nothing has reached the agent yet then, so
// asking again changes nothing it saw; a stream that broke off after it
// began is not asked again here.
var llmRetries = []time.Duration{2 * time.Second, 5 * time.Second, 10 * time.Second}

// retryAfterMax caps how long a provider's Retry-After is waited for.
const retryAfterMax = 30 * time.Second

// transient tells whether a provider's answer with this status may come
// out otherwise a moment later.
func transient(status int) bool {
	switch status {
	case http.StatusTooManyRequests, http.StatusInternalServerError, http.StatusBadGateway,
		http.StatusServiceUnavailable, http.StatusGatewayTimeout:
		return true
	}
	return false
}

func (l *LLM) post(ctx context.Context, body any) (*http.Response, error) {
	if l == nil || l.URL == "" {
		return nil, ErrNoProvider
	}
	b, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	for try := 0; ; try++ {
		resp, again, wait, err := l.postOnce(ctx, b)
		if err == nil || !again || try >= len(llmRetries) {
			if err != nil && try > 0 {
				err = fmt.Errorf("%w (asked %d times)", err, try+1)
			}
			return resp, err
		}
		if wait == 0 {
			wait = llmRetries[try]
		}
		select {
		case <-ctx.Done():
			return nil, fmt.Errorf("%w (asked %d times)", err, try+1)
		case <-time.After(wait):
		}
	}
}

// postOnce sends one request. again tells whether the failure may pass a
// moment later; wait is how long the provider asked to wait, 0 if it did
// not say.
func (l *LLM) postOnce(ctx context.Context, b []byte) (resp *http.Response, again bool, wait time.Duration, err error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimSuffix(l.URL, "/")+"/chat/completions", bytes.NewReader(b))
	if err != nil {
		return nil, false, 0, err
	}
	req.Header.Set("Content-Type", "application/json")
	if key := l.key(); key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	resp, err = l.client().Do(req)
	if err != nil {
		return nil, ctx.Err() == nil, 0, fmt.Errorf("llm: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		defer resp.Body.Close()
		data, _ := io.ReadAll(io.LimitReader(resp.Body, 2000))
		if s, perr := strconv.Atoi(resp.Header.Get("Retry-After")); perr == nil && s > 0 {
			wait = min(time.Duration(s)*time.Second, retryAfterMax)
		}
		return nil, transient(resp.StatusCode), wait, fmt.Errorf("llm: %s: %s", resp.Status, strings.TrimSpace(string(data)))
	}
	return resp, false, 0, nil
}

// Chat asks for one answer, which may call tools; extra are more fields of
// the request, e.g. the agent's sampling.
func (l *LLM) Chat(ctx context.Context, model string, messages []Message, tools []Tool, extra ...map[string]any) (Message, error) {
	body := map[string]any{"model": model, "messages": messages, "stream": false}
	if len(tools) > 0 {
		body["tools"] = tools
	}
	for _, e := range extra {
		for k, v := range e {
			body[k] = v
		}
	}
	resp, err := l.post(ctx, body)
	if err != nil {
		return Message{}, err
	}
	defer resp.Body.Close()
	var out struct {
		Choices []struct {
			Message Message `json:"message"`
		} `json:"choices"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 16<<20)).Decode(&out); err != nil {
		return Message{}, fmt.Errorf("llm: %w", err)
	}
	if len(out.Choices) == 0 {
		return Message{}, fmt.Errorf("llm: no answer")
	}
	return out.Choices[0].Message, nil
}

// Proxy sends a request as it is, with the key, and copies the answer back
// as it comes.
func (l *LLM) Proxy(ctx context.Context, w http.ResponseWriter, body map[string]any) error {
	resp, err := l.post(ctx, body)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	w.Header().Set("Content-Type", resp.Header.Get("Content-Type"))
	w.WriteHeader(http.StatusOK)
	flusher, _ := w.(http.Flusher)
	buf := make([]byte, 16<<10)
	for {
		n, err := resp.Body.Read(buf)
		if n > 0 {
			w.Write(buf[:n])
			if flusher != nil {
				flusher.Flush()
			}
		}
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return &streamBroken{err}
		}
	}
}

// streamBroken is an error after Proxy answered 200 and began the stream:
// too late for an error answer of its own.
type streamBroken struct{ err error }

func (e *streamBroken) Error() string { return "the stream broke off: " + e.err.Error() }
func (e *streamBroken) Unwrap() error { return e.err }
