package agentapi

import (
	"errors"
	"strings"
	"testing"
)

// A provider's failure, as it reaches a turn through Pi, reads plainly:
// its status, how often it was asked, its own words, and what to do.
func TestAProvidersFailureReadsPlainly(t *testing.T) {
	err := errors.New(`502: {"message":"llm: 503 Service Unavailable: {\"error\":{\"message\":\"the provider is down\"}} (asked 4 times)","type":"garrison"}`)
	got := stoppedText(err)
	for _, want := range []string{"provider did not answer (503 Service Unavailable, asked 4 times): the provider is down.", "Models page"} {
		if !strings.Contains(got, want) {
			t.Errorf("%q\nwants %q", got, want)
		}
	}
	if strings.Contains(got, "{") {
		t.Errorf("no JSON for a person: %q", got)
	}
	if got := stoppedText(errors.New("llm: 500 Internal Server Error: oops")); !strings.Contains(got, "(500 Internal Server Error)") {
		t.Errorf("a plain one: %q", got)
	}
	if got := stoppedText(errors.New("pi: its sandbox stopped")); got != "The agent stopped: its sandbox stopped" {
		t.Errorf("another failure: %q", got)
	}
}
