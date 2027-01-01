package gitserver

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

// Server serves the repos to git and the API to the control plane.
type Server struct {
	Store *Store
	// Root holds the repos, each as <id>.git, so a repo keeps its folder
	// when it moves to another unit or is renamed.
	Root string
	// ServiceKey is what the control plane's parts send to act as the
	// platform, or as an account (X-Garrison-As).
	ServiceKey string
	// Platform is the platform's own account name: it may push where a
	// rule lets it, such as the secrets of a unit's config.
	Platform string
	// URL is where people reach the server, e.g. https://git.garrison.example.com.
	URL string
	// App is the app, e.g. https://app.garrison.example.com, which has the pages of
	// changes and units: a browser opening a repo or a change here is sent
	// there. "": it is told there are none.
	App string
	// CheckFiles checks a pushed commit's YAML and JSON files of repo in
	// unit, by path, and says what is wrong with them (filecheck.Repo);
	// nil: no FilesContext is posted.
	CheckFiles func(unit, repo string, files map[string][]byte) []string

	// Builds tells whether a push of branch that changes files builds, by
	// the repo's BuildFile as it has it (runner.Parse); nil: no build is
	// waited for before it has started.
	Builds func(data []byte, branch string, files []string) (bool, error)

	Events *Hub

	repoLocks sync.Map // repo id -> *sync.Mutex: one change of a repo's refs at a time
	builds    buildWake
	autos     sync.WaitGroup // merges when green, going on (wakeAuto)
}

// Caller is who sends a request.
type Caller struct {
	Account *Account
	// Platform: the platform itself, which may do anything rules allow.
	Platform bool
	// Token is the token the account showed; nil for what comes through the
	// control plane, which names the account itself.
	Token *Token
}

// outside tells whether the caller works from outside Garrison: a person, or
// a program of theirs, with a token. What agents make and what people do in
// the app comes through the control plane.
func (c *Caller) outside() bool {
	return c.Token != nil && c.Account != nil && c.Account.Kind == KindPerson
}

// Name is the caller's name for logs and commits.
func (c *Caller) Name() string {
	switch {
	case c == nil:
		return ""
	case c.Account != nil:
		return c.Account.Name
	case c.Platform:
		return "garrison"
	}
	return "build"
}

func (s *Server) platformAccount() *Account {
	name := s.Platform
	if name == "" {
		name = "garrison"
	}
	return &Account{Name: name, Kind: "platform", Root: true}
}

var nameRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)

// ValidName accepts an account, unit or repo name.
func ValidName(n string) error {
	if !nameRE.MatchString(n) || strings.HasSuffix(n, ".git") || strings.HasSuffix(n, ".") || n == "v1" || n == "v2" {
		return fmt.Errorf("%w: name %q", ErrInvalid, n)
	}
	return nil
}

// HashToken is how a token is kept: only its hash.
func HashToken(t string) string {
	h := sha256.Sum256([]byte("garrison git token v1\x00" + t))
	return hex.EncodeToString(h[:])
}

// NewToken makes a token's secret.
func NewToken() string {
	b := make([]byte, 24)
	rand.Read(b)
	return "gt_" + hex.EncodeToString(b)
}

// caller authenticates r: the service key (as the platform, or as the
// account X-Garrison-As names), or an account's token as the password of
// basic auth or a bearer token. nil: nobody.
func (s *Server) caller(r *http.Request) (*Caller, error) {
	secret := ""
	user := ""
	if u, p, ok := r.BasicAuth(); ok {
		user, secret = u, p
	} else if t, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer "); ok {
		secret = t
	} else if t, ok := strings.CutPrefix(r.Header.Get("Authorization"), "token "); ok {
		secret = t
	}
	if secret == "" {
		return nil, nil
	}
	if s.ServiceKey != "" && subtle.ConstantTimeCompare([]byte(secret), []byte(s.ServiceKey)) == 1 {
		as := r.Header.Get("X-Garrison-As")
		// The platform's own account is the installation's admin, who
		// signs in to the app as a person too: acting as it is the
		// platform.
		if as == "" || strings.EqualFold(as, s.platformAccount().Name) {
			return &Caller{Platform: true, Account: s.platformAccount()}, nil
		}
		var a *Account
		err := s.Store.View(func(tx *Tx) (err error) { a, err = tx.Account(as); return })
		if err != nil {
			return nil, fmt.Errorf("%w: no account %s", ErrForbidden, as)
		}
		if a.Locked {
			return nil, fmt.Errorf("%w: the account %s is locked", ErrForbidden, as)
		}
		return &Caller{Account: a}, nil
	}
	var c *Caller
	err := s.Store.View(func(tx *Tx) error {
		tok, err := tx.TokenByHash(HashToken(secret))
		if err != nil {
			return err
		}
		if user != "" && !strings.EqualFold(user, tok.Account) && user != "token" && user != "x-access-token" && user != "oauth2" {
			return ErrForbidden
		}
		a, err := tx.Account(tok.Account)
		if err != nil {
			return err
		}
		if a.Locked || tok.Expires != nil && !time.Now().Before(*tok.Expires) {
			return ErrForbidden
		}
		c = &Caller{Account: a, Token: tok}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("%w: the token is not valid", ErrForbidden)
	}
	return c, nil
}

// Handler routes the server's requests.
func (s *Server) Handler() http.Handler {
	if s.Events == nil {
		s.Events = NewHub()
	}
	mux := http.NewServeMux()
	s.routes(mux)
	s.wakeAllAutos()
	return mux
}

// lock serializes what changes a repo's refs through the API.
func (s *Server) lock(id int64) func() {
	m, _ := s.repoLocks.LoadOrStore(id, &sync.Mutex{})
	mu := m.(*sync.Mutex)
	mu.Lock()
	return mu.Unlock
}

func (s *Server) bare(r *Repo) *Bare {
	return &Bare{Dir: filepath.Join(s.Root, fmt.Sprintf("%d.git", r.ID))}
}

// apiError is an error the API answers with its status.
type apiError struct {
	Status  int    `json:"-"`
	Message string `json:"message"`
}

func (e *apiError) Error() string { return e.Message }

func statusOf(err error) int {
	var ae *apiError
	switch {
	case errors.As(err, &ae):
		return ae.Status
	case errors.Is(err, ErrNotFound):
		return http.StatusNotFound
	case errors.Is(err, ErrForbidden):
		return http.StatusForbidden
	case errors.Is(err, ErrExists), errors.Is(err, ErrConflict):
		return http.StatusConflict
	case errors.Is(err, ErrInvalid):
		return http.StatusBadRequest
	case errors.Is(err, context.Canceled):
		return 499
	}
	return http.StatusInternalServerError
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, r *http.Request, err error) {
	st := statusOf(err)
	if st >= 500 {
		log.Printf("git: %s %s: %v", r.Method, r.URL.Path, err)
	}
	writeJSON(w, st, map[string]string{"message": err.Error()})
}

// readJSON decodes the request's body into v, refusing unknown fields.
func readJSON(r *http.Request, v any) error {
	d := json.NewDecoder(http.MaxBytesReader(nil, r.Body, 64<<20))
	d.DisallowUnknownFields()
	if err := d.Decode(v); err != nil {
		return fmt.Errorf("%w: %v", ErrInvalid, err)
	}
	return nil
}

// KeyFrom is the service key of the Git server, which the control plane's
// parts derive from the admin password they hold, as the agent service's.
func KeyFrom(adminPassword string) string {
	m := hmac.New(sha256.New, []byte(adminPassword))
	m.Write([]byte("garrison git v1"))
	return hex.EncodeToString(m.Sum(nil))
}
