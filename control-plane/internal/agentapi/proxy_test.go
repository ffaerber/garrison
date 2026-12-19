package agentapi

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// A model whose stream breaks off after it began: Proxy says so with
// streamBroken, for the caller not to write an error answer into the
// stream; an answer refused at once stays a plain error.
func TestAStreamThatBreaksOffIsNotAnsweredAgain(t *testing.T) {
	quickRetries(t)
	llm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "refuse") {
			http.Error(w, "no", http.StatusTooManyRequests)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Content-Length", "1000") // more than comes: the body ends short
		w.Write([]byte("data: {\"choices\":[]}\n\n"))
	}))
	defer llm.Close()

	rec := httptest.NewRecorder()
	err := (&LLM{URL: llm.URL, HTTP: llm.Client()}).Proxy(context.Background(), rec, map[string]any{"model": "m"})
	var broken *streamBroken
	if !errors.As(err, &broken) {
		t.Fatalf("a stream that broke off: %v, want streamBroken", err)
	}
	if rec.Code != 200 || !strings.HasPrefix(rec.Body.String(), "data: ") {
		t.Fatalf("what came before it is passed on: %d %q", rec.Code, rec.Body.String())
	}

	err = (&LLM{URL: llm.URL + "/refuse", HTTP: llm.Client()}).Proxy(context.Background(), httptest.NewRecorder(), map[string]any{"model": "m"})
	if err == nil || errors.As(err, &broken) {
		t.Fatalf("a refusal before the stream: %v, want a plain error", err)
	}
}

// quickRetries makes the waits between asking a provider again short.
func quickRetries(t *testing.T) {
	was := llmRetries
	llmRetries = []time.Duration{time.Millisecond, time.Millisecond, time.Millisecond}
	t.Cleanup(func() { llmRetries = was })
}

// A provider that fails for a moment is asked again, and its answer passed
// on; one that stays down is asked four times, and its failure says so; a
// refusal that will not pass (400) is not asked again.
func TestAProviderThatFailsForAMomentIsAskedAgain(t *testing.T) {
	quickRetries(t)
	var calls atomic.Int32
	fail := int32(2)
	llm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := calls.Add(1)
		switch {
		case strings.Contains(r.URL.Path, "bad"):
			http.Error(w, "bad request", http.StatusBadRequest)
		case n <= fail:
			http.Error(w, "busy", http.StatusServiceUnavailable)
		default:
			w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"pelican"}}]}`))
		}
	}))
	defer llm.Close()
	l := &LLM{URL: llm.URL, HTTP: llm.Client()}
	m, err := l.Chat(context.Background(), "m", nil, nil)
	if err != nil || m.Text() != "pelican" || calls.Load() != 3 {
		t.Fatalf("after two failures: %q, %v, %d calls", m.Text(), err, calls.Load())
	}

	calls.Store(0)
	fail = 100
	_, err = l.Chat(context.Background(), "m", nil, nil)
	if err == nil || !strings.Contains(err.Error(), "503") || !strings.Contains(err.Error(), "(asked 4 times)") || calls.Load() != 4 {
		t.Fatalf("down: %v, %d calls", err, calls.Load())
	}

	calls.Store(0)
	_, err = (&LLM{URL: llm.URL + "/bad", HTTP: llm.Client()}).Chat(context.Background(), "m", nil, nil)
	if err == nil || calls.Load() != 1 {
		t.Fatalf("a 400: %v, %d calls", err, calls.Load())
	}
}
