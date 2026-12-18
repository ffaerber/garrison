package agentapi

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// A model whose stream breaks off after it began: Proxy says so with
// streamBroken, for the caller not to write an error answer into the
// stream; an answer refused at once stays a plain error.
func TestAStreamThatBreaksOffIsNotAnsweredAgain(t *testing.T) {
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
