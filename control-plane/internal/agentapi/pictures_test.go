package agentapi

import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"garrison/control-plane/internal/events"
	"garrison/control-plane/internal/sandbox"
)

func aPhoto(t *testing.T) []byte {
	img := image.NewRGBA(image.Rect(0, 0, 40, 30))
	img.Set(3, 3, color.RGBA{200, 0, 0, 255})
	var b bytes.Buffer
	if err := jpeg.Encode(&b, img, nil); err != nil {
		t.Fatal(err)
	}
	// As a phone writes it: an EXIF segment with a place, after the start.
	exif := []byte("Exif\x00\x00GPSLatitude 60.17 N")
	seg := append([]byte{0xFF, 0xE1, 0, byte(len(exif) + 2)}, exif...)
	return append(append(append([]byte{}, b.Bytes()[:2]...), seg...), b.Bytes()[2:]...)
}

func TestAPictureKeepsNothingOfThePhone(t *testing.T) {
	raw := aPhoto(t)
	if !bytes.Contains(raw, []byte("GPSLatitude")) {
		t.Fatal("the test's photo has no place in it")
	}
	out, err := asJPEG(raw)
	if err != nil || bytes.Contains(out, []byte("GPS")) || bytes.Contains(out, []byte("Exif")) {
		t.Errorf("%v, %d bytes", err, len(out))
	}
	// What a PNG shows through is white, not black.
	var b bytes.Buffer
	png.Encode(&b, image.NewNRGBA(image.Rect(0, 0, 8, 8)))
	out, err = asJPEG(b.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	img, _ := jpeg.Decode(bytes.NewReader(out))
	if r, _, _, _ := img.At(4, 4).RGBA(); r < 0xF000 {
		t.Errorf("see-through became %x", r)
	}
	for _, bad := range []string{"", "GIF89a....", "<svg/>"} {
		if _, err := asJPEG([]byte(bad)); err == nil {
			t.Errorf("%q was taken", bad)
		}
	}
}

// A person sends a photo: the model that sees says what is on it, the
// agent's own model reads that, and may ask more; nobody else's agent may.
func TestAPictureIsLookedAtForTheAgent(t *testing.T) {
	s, llm, _ := setup(t)
	s.Chats = &events.MemoryChats{}
	var mu sync.Mutex
	var asked []string
	eyes := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct{ Messages []Message }
		json.NewDecoder(r.Body).Decode(&body)
		raw, _ := json.Marshal(body.Messages)
		mu.Lock()
		asked = append(asked, string(raw))
		mu.Unlock()
		w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"A receipt, total 34.80."}}]}`))
	}))
	defer eyes.Close()
	id, _ := s.Chats.MakeChat(context.Background(), events.Chat{Person: "alice", Agent: "homepage/reader"})
	say := func(pictures ...[]byte) *httptest.ResponseRecorder {
		body, _ := json.Marshal(map[string]any{"text": "", "pictures": pictures})
		r := httptest.NewRequest(http.MethodPost, "/app/chats/1/messages", bytes.NewReader(body))
		r.Header.Set("Authorization", "Bearer tok-alice")
		w := httptest.NewRecorder()
		s.Handler().ServeHTTP(w, r)
		return w
	}
	lastAsked := func() string {
		raw, _ := json.Marshal(llm.requests[len(llm.requests)-1])
		return string(raw)
	}
	// Without a model that sees, the agent knows that it saw nothing.
	if w := say(aPhoto(t)); w.Code != 200 || !strings.Contains(lastAsked(), "No model that sees pictures is chosen") {
		t.Fatalf("no eyes: %d %s", w.Code, w.Body)
	}
	s.Eyes = &LLM{URL: eyes.URL}
	if w := say(aPhoto(t), aPhoto(t)); w.Code != 200 || !strings.Contains(w.Body.String(), "Looking at picture 2 of 2") {
		t.Fatalf("with eyes: %d %s", w.Code, w.Body)
	}
	if len(asked) != 2 || !strings.Contains(asked[0], "data:image/jpeg;base64,") {
		t.Fatalf("the model that sees was asked %d times", len(asked))
	}
	if got := lastAsked(); !strings.Contains(got, "A receipt, total 34.80.") || strings.Contains(got, "base64") {
		t.Errorf("the agent read %s", got)
	}
	msgs, _ := s.Chats.ChatMessages(context.Background(), id)
	pics := msgs[2].Pictures
	if len(pics) != 2 || pics[0].Says != "A receipt, total 34.80." {
		t.Fatalf("kept: %+v", msgs)
	}

	ask := func(person, picture string) (string, bool) {
		raw, _ := json.Marshal(map[string]string{"picture": picture, "question": "What is the total?"})
		return s.lookAtPicture(context.Background(), sandbox.Caller{Person: person, Note: "n"}, raw)
	}
	if out, isErr := ask("alice", pics[0].ID); isErr || !strings.Contains(out, "34.80") {
		t.Errorf("alice's agent: %s", out)
	}
	if out, isErr := ask("bob", pics[0].ID); !isErr || strings.Contains(out, "34.80") {
		t.Errorf("bob's agent: %s", out)
	}
	if w := say([]byte("no picture")); w.Code != http.StatusBadRequest {
		t.Errorf("what is no picture: %d", w.Code)
	}
}
