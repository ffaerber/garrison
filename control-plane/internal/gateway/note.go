package gateway

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"garrison/control-plane/internal/agents"
)

// NoteHeader carries the agent service's note of whom a run is for.
const NoteHeader = "X-Garrison-Note"

// NoteLasts is how long a note holds: the longest turn, with a margin.
const NoteLasts = agents.MaxTurn + 5*time.Minute

// NoteKey signs the notes. The agent service and the gateway derive it from
// the admin password they hold. It is another than ServiceKey, which goes
// along with every request: who sees one cannot write a note with it.
func NoteKey(adminPassword string) string {
	m := hmac.New(sha256.New, []byte(adminPassword))
	m.Write([]byte("garrison note of the asker v1"))
	return hex.EncodeToString(m.Sum(nil))
}

// note is who asked, as their sign-in said when they did.
type note struct {
	Name  string `json:"name"`
	Email string `json:"email,omitempty"`
	Admin bool   `json:"admin,omitempty"`
	Until int64  `json:"until"`
}

// WriteNote is a signed note that p asked, good until then. The agent
// service writes it once it has checked the person's token, and keeps it
// for the run in the token's place: a token signs the person in anywhere in
// the installation, a note says only to the gateway whose rights hold.
func WriteNote(key string, p Person, until time.Time) string {
	data, _ := json.Marshal(note{p.Name, p.Email, p.Admin, until.Unix()})
	body := base64.RawURLEncoding.EncodeToString(data)
	return body + "." + signNote(key, body)
}

// ReadNote is the person of a note that key signed and that still holds.
func ReadNote(key, s string) (Person, error) {
	body, sig, ok := strings.Cut(s, ".")
	if key == "" || !ok || !hmac.Equal([]byte(sig), []byte(signNote(key, body))) {
		return Person{}, errors.New("the note of who asked is not signed by the agent service")
	}
	data, err := base64.RawURLEncoding.DecodeString(body)
	if err != nil {
		return Person{}, err
	}
	var n note
	if err := json.Unmarshal(data, &n); err != nil {
		return Person{}, err
	}
	if time.Now().Unix() > n.Until {
		return Person{}, errors.New("the note of who asked has run out: it holds as long as a turn may take")
	}
	if !userName.MatchString(n.Name) {
		return Person{}, errors.New("the note names nobody")
	}
	return Person{Name: n.Name, Email: n.Email, Admin: n.Admin}, nil
}

func signNote(key, body string) string {
	m := hmac.New(sha256.New, []byte(key))
	m.Write([]byte(body))
	return hex.EncodeToString(m.Sum(nil))
}
