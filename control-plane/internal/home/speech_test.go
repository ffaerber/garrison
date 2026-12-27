package home

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// voiceServices fakes Kokoro and the Whisper ASR web service, recording
// what they were asked.
func voiceServices(t *testing.T) (*Voice, *[]string) {
	var asked []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/audio/speech":
			var in map[string]any
			json.NewDecoder(r.Body).Decode(&in)
			asked = append(asked, "speak "+in["input"].(string)+" voice="+toString(in["voice"]))
			w.Header().Set("Content-Type", "audio/mpeg")
			w.Write([]byte("ID3mp3"))
		case "/asr":
			f, _, err := r.FormFile("audio_file")
			if err != nil {
				t.Errorf("no audio_file: %v", err)
				return
			}
			audio, _ := io.ReadAll(f)
			asked = append(asked, "asr "+string(audio)+" "+r.URL.RawQuery)
			w.Write([]byte(`{"text":" Deploy the todo app. ","segments":[],"language":"en"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return &Voice{TTS: srv.URL + "/", STT: srv.URL}, &asked
}

func toString(v any) string {
	s, _ := v.(string)
	return s
}

// An answer is read aloud without its markup, code or addresses, and what a
// person says is written down; /v1/me tells the front end both are there.
func TestVoice(t *testing.T) {
	s := traceServer()
	var asked *[]string
	s.Voice, asked = voiceServices(t)
	h := s.APIHandler("https://app.garrison.home.test")

	said, _ := json.Marshal(map[string]string{"text": "## Done\n\nThe **todo** app runs at [its page](https://todo.home.test).\n\n```sh\nkubectl get pods\n```"})
	r := httptest.NewRequest("POST", "/v1/speech", strings.NewReader(string(said)))
	r.Header.Set(UserHeader, "bob")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != 200 || w.Header().Get("Content-Type") != "audio/mpeg" || w.Body.String() != "ID3mp3" {
		t.Fatalf("speech: %d %s", w.Code, w.Body.String())
	}
	if want := "speak Done\n\nThe todo app runs at its page. voice="; len(*asked) != 1 || (*asked)[0] != want {
		t.Errorf("asked %q, want %q", *asked, want)
	}

	r = httptest.NewRequest("POST", "/v1/transcribe?language=en", strings.NewReader("webm-bytes"))
	r.Header.Set(UserHeader, "bob")
	r.Header.Set("Content-Type", "audio/webm")
	w = httptest.NewRecorder()
	h.ServeHTTP(w, r)
	var got Transcript
	if json.Unmarshal(w.Body.Bytes(), &got); w.Code != 200 || got.Text != "Deploy the todo app." || got.Language != "en" {
		t.Fatalf("transcribe: %d %s", w.Code, w.Body.String())
	}
	if last := (*asked)[len(*asked)-1]; last != "asr webm-bytes language=en&output=json" {
		t.Errorf("asked %q", last)
	}

	for _, bad := range []struct{ path, body string }{
		{"/v1/speech", `{"text":"` + "```\\ncode only\\n```" + `"}`},
		{"/v1/speech", `{"text":"hi","voice":"../x"}`},
		{"/v1/transcribe", ""},
		{"/v1/transcribe?language=english!", "x"},
	} {
		r = httptest.NewRequest("POST", bad.path, strings.NewReader(bad.body))
		r.Header.Set(UserHeader, "bob")
		w = httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != http.StatusBadRequest {
			t.Errorf("%s %q: %d", bad.path, bad.body, w.Code)
		}
	}

	var m me
	json.Unmarshal(apiGet(h, "bob", "/v1/me").Body.Bytes(), &m)
	if !m.Speech || !m.Transcribe {
		t.Errorf("me: %+v", m)
	}
	s.Voice.STT = ""
	json.Unmarshal(apiGet(h, "bob", "/v1/me").Body.Bytes(), &m)
	if !m.Speech || m.Transcribe {
		t.Errorf("me without STT: %+v", m)
	}
}

// A long answer is cut at a sentence, within MaxSpoken.
func TestSpokenIsCut(t *testing.T) {
	long := strings.Repeat("A sentence of words. ", 400)
	got := Spoken(long)
	if len(got) > MaxSpoken || !strings.HasSuffix(got, ".") {
		t.Errorf("%d characters, ends %q", len(got), got[len(got)-10:])
	}
	if got := Spoken("- one\n- two\n\n1. three\n> quoted\n\n---\n"); got != "one\ntwo\n\nthree\nquoted" {
		t.Errorf("%q", got)
	}
}
