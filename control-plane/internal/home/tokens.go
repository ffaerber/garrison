package home

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"strconv"
	"strings"

	"garrison/control-plane/internal/events"
	"garrison/control-plane/internal/gitserver"
)

// Tokens are a person's own tokens for git over HTTPS (docs/git.md),
// made, listed and deleted in the Git server as the person
// (gateway.Git).
type Tokens interface {
	Tokens(ctx context.Context, person string) ([]gitserver.Token, error)
	MakeToken(ctx context.Context, person string, in gitserver.TokenIn) (*gitserver.TokenOut, error)
	// Writable are the repos a limited token of theirs may be for.
	Writable(ctx context.Context, person string) ([]string, error)
	DeleteToken(ctx context.Context, person string, id int64) error
}

// tokenJSON is one token; Secret only in the answer that made it.
type tokenJSON struct {
	ID      int64  `json:"id"`
	Name    string `json:"name"`
	Last4   string `json:"last4"`
	Created string `json:"created"`
	// Expires is when it stops working; Repos, if any, are the only ones it
	// reads and proposes changes to (gitserver, limited.go).
	Expires string   `json:"expires,omitempty"`
	Repos   []string `json:"repos,omitempty"`
	Secret  string   `json:"secret,omitempty"`
}

// tokensJSON is a person's tokens and how git uses them.
type tokensJSON struct {
	Tokens []tokenJSON `json:"tokens"`
	// Clone is how to clone with one, e.g. https://git.garrison.example.com/<unit>/<repo>.git.
	Clone string `json:"clone"`
	User  string `json:"user"`
	// Repos are those a token may be limited to.
	Repos []string `json:"repos"`
}

func tokenOf(t gitserver.Token) tokenJSON {
	const at = "2006-01-02T15:04:05Z"
	out := tokenJSON{ID: t.ID, Name: t.Name, Last4: t.Last4, Created: t.Created.UTC().Format(at), Repos: t.Repos}
	if t.Expires != nil {
		out.Expires = t.Expires.UTC().Format(at)
	}
	return out
}

// tokenRefused answers what the Git server refused, in plain words.
func tokenRefused(w http.ResponseWriter, what string, err error) {
	switch {
	case errors.Is(err, gitserver.ErrInvalid):
		apiError(w, http.StatusBadRequest, "A token needs a name, up to 100 characters; one for a program also repos you may write to, and an end within a year.")
	case errors.Is(err, gitserver.ErrForbidden):
		apiError(w, http.StatusForbidden, "Only you manage your tokens.")
	case errors.Is(err, gitserver.ErrNotFound):
		apiError(w, http.StatusNotFound, "There is no such token, or your account in the Git server is not made yet.")
	default:
		log.Printf("home: api: %s: %v", what, err)
		apiError(w, http.StatusServiceUnavailable, "The Git server cannot be reached right now; try again.")
	}
}

// mayHaveTokens: people only, not the platform's own account, whose
// rights are the platform's.
func (s *Server) mayHaveTokens(w http.ResponseWriter, person string) bool {
	if s.PlatformUser != "" && strings.EqualFold(person, s.PlatformUser) {
		apiError(w, http.StatusForbidden, "The platform's account has no tokens of its own: sign in as a person.")
		return false
	}
	return true
}

func (s *Server) apiTokens(w http.ResponseWriter, r *http.Request, v events.Visibility) {
	if !s.mayHaveTokens(w, v.Person) {
		return
	}
	list, err := s.Tokens.Tokens(r.Context(), v.Person)
	if err != nil {
		tokenRefused(w, "tokens of "+v.Person, err)
		return
	}
	out := tokensJSON{Tokens: []tokenJSON{}, Clone: "https://git.garrison." + s.Domain + "/<unit>/<repo>.git", User: v.Person}
	if out.Repos, err = s.Tokens.Writable(r.Context(), v.Person); err != nil {
		tokenRefused(w, "repos of "+v.Person, err)
		return
	}
	for _, t := range list {
		out.Tokens = append(out.Tokens, tokenOf(t))
	}
	writeJSON(w, out)
}

func (s *Server) apiMakeToken(w http.ResponseWriter, r *http.Request, v events.Visibility) {
	if !s.mayHaveTokens(w, v.Person) {
		return
	}
	var in gitserver.TokenIn
	if !readJSON(w, r, 16384, &in) {
		return
	}
	in.Name = strings.TrimSpace(in.Name)
	t, err := s.Tokens.MakeToken(r.Context(), v.Person, in)
	if err != nil {
		tokenRefused(w, "a token of "+v.Person, err)
		return
	}
	out := tokenOf(t.Token)
	out.Secret = t.Secret
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusCreated)
	json.NewEncoder(w).Encode(out)
}

func (s *Server) apiDeleteToken(w http.ResponseWriter, r *http.Request, v events.Visibility) {
	if !s.mayHaveTokens(w, v.Person) {
		return
	}
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		apiError(w, http.StatusNotFound, "There is no such token.")
		return
	}
	if err := s.Tokens.DeleteToken(r.Context(), v.Person, id); err != nil {
		tokenRefused(w, "deleting a token of "+v.Person, err)
		return
	}
	writeJSON(w, map[string]bool{"deleted": true})
}
