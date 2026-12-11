package home

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"garrison/control-plane/internal/events"
)

// Voice is the installation's speech services, outside Garrison, for the
// chats: TTS an OpenAI-style /v1/audio/speech (e.g. Kokoro), the one the
// agents' generate_speech uses; STT a Whisper ASR web service (/asr). Either
// may be empty. What is said stays on the person's own services.
type Voice struct {
	TTS, STT string
	HTTP     *http.Client
}

// MaxSpoken is the longest text read aloud at once; MaxRecording the
// largest recording written down.
const (
	MaxSpoken    = 4000
	MaxRecording = 10 << 20 // minutes of the browser's Opus; the API has 128 MiB
)

var (
	voiceName = regexp.MustCompile(`^[A-Za-z0-9_.+-]{1,64}$`)
	language  = regexp.MustCompile(`^[a-z]{2,3}$`)
)

func (v *Voice) client() *http.Client {
	if v.HTTP != nil {
		return v.HTTP
	}
	return http.DefaultClient
}

// Speak asks the TTS service for text in voice (its default if empty), as MP3.
func (v *Voice) Speak(ctx context.Context, text, voice string) ([]byte, error) {
	body := map[string]any{"model": "kokoro", "input": text, "response_format": "mp3"}
	if voice != "" {
		body["voice"] = voice
	}
	raw, _ := json.Marshal(body)
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "POST", strings.TrimSuffix(v.TTS, "/")+"/v1/audio/speech", bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	return v.do(req, "text-to-speech")
}

// Transcript is what a recording says.
type Transcript struct {
	Text     string `json:"text"`
	Language string `json:"language"`
}

// Transcribe asks the STT service what audio says, in lang if given.
func (v *Voice) Transcribe(ctx context.Context, audio []byte, lang string) (Transcript, error) {
	var form bytes.Buffer
	mw := multipart.NewWriter(&form)
	part, _ := mw.CreateFormFile("audio_file", "said")
	part.Write(audio)
	mw.Close()
	q := url.Values{"output": {"json"}}
	if lang != "" {
		q.Set("language", lang)
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "POST", strings.TrimSuffix(v.STT, "/")+"/asr?"+q.Encode(), &form)
	if err != nil {
		return Transcript{}, err
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())
	raw, err := v.do(req, "speech-to-text")
	if err != nil {
		return Transcript{}, err
	}
	var t Transcript
	if err := json.Unmarshal(raw, &t); err != nil {
		return Transcript{}, fmt.Errorf("the speech-to-text service answered no transcript")
	}
	t.Text = strings.TrimSpace(t.Text)
	return t, nil
}

func (v *Voice) do(req *http.Request, what string) ([]byte, error) {
	resp, err := v.client().Do(req)
	if err != nil {
		return nil, fmt.Errorf("the %s service cannot be reached", what)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 64<<20))
	if err != nil {
		return nil, fmt.Errorf("the %s service broke off", what)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("the %s service answered %d", what, resp.StatusCode)
	}
	return raw, nil
}

var (
	fences   = regexp.MustCompile("(?s)```.*?(```|$)")
	images   = regexp.MustCompile(`!\[([^\]]*)\]\([^)]*\)`)
	links    = regexp.MustCompile(`\[([^\]]*)\]\([^)]*\)`)
	urls     = regexp.MustCompile(`https?://\S+`)
	marks    = regexp.MustCompile("(?m)^[ \\t]{0,3}(#{1,6}\\s+|>\\s?|[-*+]\\s+|\\d+[.)]\\s+)|[*_`~|]")
	rules    = regexp.MustCompile(`(?m)^[ \t]*[-=]{3,}[ \t]*$`)
	newlines = regexp.MustCompile(`\n{2,}`)
)

// Spoken is an answer's markdown as it is read aloud: code blocks, links'
// addresses and markup left out, and at most MaxSpoken characters, ending
// at a sentence where it can.
func Spoken(md string) string {
	s := fences.ReplaceAllString(md, "")
	s = images.ReplaceAllString(s, "$1")
	s = links.ReplaceAllString(s, "$1")
	s = urls.ReplaceAllString(s, "")
	s = rules.ReplaceAllString(s, "")
	s = marks.ReplaceAllString(s, "")
	s = strings.TrimSpace(newlines.ReplaceAllString(s, "\n\n"))
	if len(s) > MaxSpoken {
		s = s[:MaxSpoken]
		if i := strings.LastIndexAny(s, ".!?\n"); i > MaxSpoken/2 {
			s = s[:i+1]
		}
		s = strings.ToValidUTF8(s, "")
	}
	return s
}

func (s *Server) apiSpeech(w http.ResponseWriter, r *http.Request, _ events.Visibility) {
	var in struct {
		Text  string `json:"text"`
		Voice string `json:"voice"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&in); err != nil {
		apiError(w, http.StatusBadRequest, "send text to say, as JSON")
		return
	}
	text := Spoken(in.Text)
	if text == "" {
		apiError(w, http.StatusBadRequest, "nothing to say: text is empty, or only code and links")
		return
	}
	if in.Voice != "" && !voiceName.MatchString(in.Voice) {
		apiError(w, http.StatusBadRequest, "no such voice: "+in.Voice)
		return
	}
	mp3, err := s.Voice.Speak(r.Context(), text, in.Voice)
	if err != nil {
		apiError(w, http.StatusBadGateway, err.Error())
		return
	}
	w.Header().Set("Content-Type", "audio/mpeg")
	w.Header().Set("Cache-Control", "no-store")
	w.Write(mp3)
}

func (s *Server) apiTranscribe(w http.ResponseWriter, r *http.Request, _ events.Visibility) {
	lang := r.URL.Query().Get("language")
	if lang != "" && !language.MatchString(lang) {
		apiError(w, http.StatusBadRequest, "language is a code such as en or de")
		return
	}
	audio, err := io.ReadAll(io.LimitReader(r.Body, MaxRecording+1))
	switch {
	case err != nil:
		apiError(w, http.StatusBadRequest, "the recording broke off")
		return
	case len(audio) == 0:
		apiError(w, http.StatusBadRequest, "send the recording as the request's body")
		return
	case len(audio) > MaxRecording:
		apiError(w, http.StatusRequestEntityTooLarge, "the recording is larger than the 10 MB written down at once")
		return
	}
	t, err := s.Voice.Transcribe(r.Context(), audio, lang)
	if err != nil {
		apiError(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, t)
}
