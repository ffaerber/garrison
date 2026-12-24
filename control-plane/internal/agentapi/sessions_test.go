package agentapi

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"garrison/control-plane/internal/events"
	"garrison/control-plane/internal/sandbox"
)

// sessionStore keeps sessions in memory.
type sessionStore struct {
	files   map[string]string // by name/file
	patches map[string][]events.SessionPatch
	idle    []string
	deleted []string
}

func (m *sessionStore) SessionFiles(_ context.Context, name string) ([]events.SessionFile, error) {
	var out []events.SessionFile
	for k, v := range m.files {
		if f, ok := strings.CutPrefix(k, name+"/"); ok {
			out = append(out, events.SessionFile{File: f, Size: int64(len(v))})
		}
	}
	return out, nil
}
func (m *sessionStore) SessionData(_ context.Context, name, file string) ([]byte, error) {
	return []byte(m.files[name+"/"+file]), nil
}
func (m *sessionStore) AddSession(_ context.Context, name, file string, offset int64, data []byte) error {
	had := m.files[name+"/"+file]
	if offset == 0 {
		had = ""
	}
	if int64(len(had)) != offset {
		return events.ErrSessionOffset
	}
	m.files[name+"/"+file] = had + string(data)
	return nil
}
func (m *sessionStore) SetSessionPatches(_ context.Context, name string, p []events.SessionPatch) error {
	m.patches[name] = p
	return nil
}
func (m *sessionStore) SessionPatches(_ context.Context, name string) ([]events.SessionPatch, error) {
	return m.patches[name], nil
}
func (m *sessionStore) IdleSessions(_ context.Context, since time.Time) ([]string, error) {
	if time.Since(since) > 30*24*time.Hour {
		return m.idle[:1], nil
	}
	return m.idle, nil
}
func (m *sessionStore) DeleteSession(_ context.Context, name string) error {
	m.deleted = append(m.deleted, name)
	return nil
}

func TestASandboxKeepsItsOwnSession(t *testing.T) {
	s, _, _ := setup(t)
	d := withSandboxes(t, s)
	store := &sessionStore{files: map[string]string{}, patches: map[string][]events.SessionPatch{}}
	s.Sessions = store
	h := s.SandboxHandler()
	var token string
	do := func(method, path, tok, body string) (int, string) {
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.Header.Set("Authorization", "Bearer "+tok)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		b, _ := io.ReadAll(w.Body)
		return w.Code, string(b)
	}
	want := sandbox.Want{Key: "chat\x00todo/coder", Agent: "todo/coder", Person: "alice"}
	err := s.Sandboxes.Turn(context.Background(), want, sandbox.Run{}, func(*sandbox.Session) error {
		for _, c := range d.Containers { // the only one
			for _, kv := range c.Env {
				if v, ok := strings.CutPrefix(kv, "GARRISON_TOKEN="); ok {
					token = v
				}
			}
		}
		return nil
	})
	if err != nil || token == "" {
		t.Fatalf("no sandbox: %v, token %q", err, token)
	}
	// Between turns too, when it may do nothing else.
	if code, _ := do("GET", "/tools", token, ""); code != http.StatusUnauthorized {
		t.Errorf("tools between turns: %d", code)
	}
	if code, body := do("GET", "/session", token, ""); code != 200 || strings.TrimSpace(body) != "[]" {
		t.Errorf("a new session: %d %s", code, body)
	}
	if code, _ := do("POST", "/session?file=a.jsonl&offset=0", token, "one\n"); code != http.StatusNoContent {
		t.Errorf("the first piece: %d", code)
	}
	if code, _ := do("POST", "/session?file=a.jsonl&offset=4", token, "two\n"); code != http.StatusNoContent {
		t.Errorf("the next: %d", code)
	}
	if code, _ := do("POST", "/session?file=a.jsonl&offset=99", token, "x"); code != http.StatusConflict {
		t.Errorf("one that does not go on: %d", code)
	}
	if got := store.files[sandbox.Name(want.Key)+"/a.jsonl"]; got != "one\ntwo\n" {
		t.Errorf("kept %q", got)
	}
	if code, body := do("GET", "/session?file=a.jsonl", token, ""); code != 200 || body != "one\ntwo\n" {
		t.Errorf("read back: %d %q", code, body)
	}
	for _, bad := range []string{"../a.jsonl", "a.txt", ""} {
		if code, _ := do("POST", "/session?offset=0&file="+bad, token, "x"); code != http.StatusBadRequest {
			t.Errorf("file %q: %d", bad, code)
		}
	}
	if code, _ := do("GET", "/session", "another", ""); code != http.StatusUnauthorized {
		t.Errorf("a stranger: %d", code)
	}
}

func TestIdleSessionsAreTidied(t *testing.T) {
	s, _, _ := setup(t)
	withSandboxes(t, s)
	engine := &volumes{Engine: s.Sandboxes.Engine, names: []string{"garrison-agent-old", "garrison-agent-idle", "garrison-agent-unknown"}}
	s.Sandboxes.Engine = engine
	store := &sessionStore{idle: []string{"garrison-agent-old", "garrison-agent-idle"}}
	s.Sessions = store
	if err := s.tidySessions(context.Background(), time.Now()); err != nil {
		t.Fatal(err)
	}
	// A workspace whose session is not kept here stays: it is all there is.
	if strings.Join(engine.removed, " ") != "garrison-agent-old garrison-agent-idle" {
		t.Errorf("removed %v", engine.removed)
	}
	if strings.Join(store.deleted, " ") != "garrison-agent-old" {
		t.Errorf("forgot %v", store.deleted)
	}
}

type volumes struct {
	sandbox.Engine
	names, removed []string
}

func (v *volumes) Volumes(context.Context, string) ([]string, error) { return v.names, nil }
func (v *volumes) RemoveVolume(_ context.Context, name string) error {
	v.removed = append(v.removed, name)
	return nil
}
