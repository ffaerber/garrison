package home

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"garrison/control-plane/internal/gitserver"
)

// fakeTokens keeps tokens per person, as the Git server would.
type fakeTokens struct {
	next int64
	by   map[string][]gitserver.Token
}

func (f *fakeTokens) Tokens(_ context.Context, person string) ([]gitserver.Token, error) {
	return f.by[person], nil
}

func (f *fakeTokens) Writable(context.Context, string) ([]string, error) {
	return []string{"todo/web"}, nil
}

func (f *fakeTokens) MakeToken(_ context.Context, person string, in gitserver.TokenIn) (*gitserver.TokenOut, error) {
	name := in.Name
	if name == "" {
		return nil, &gitserver.Error{Status: 400, Message: "a token needs a name"}
	}
	f.next++
	t := gitserver.Token{ID: f.next, Account: person, Name: name, Repos: in.Repos, Last4: "abcd", Created: time.Unix(0, 0)}
	f.by[person] = append(f.by[person], t)
	return &gitserver.TokenOut{Token: t, Secret: "gt_secret_abcd"}, nil
}

func (f *fakeTokens) DeleteToken(_ context.Context, person string, id int64) error {
	for i, t := range f.by[person] {
		if t.ID == id {
			f.by[person] = append(f.by[person][:i], f.by[person][i+1:]...)
			return nil
		}
	}
	return &gitserver.Error{Status: 404, Message: "no such token"}
}

// A person makes a token for git, sees its secret once, lists it without
// it and deletes it; another person never sees it, and the platform's own
// account has none.
func TestTokensInTheAPI(t *testing.T) {
	s, _ := server()
	f := &fakeTokens{by: map[string][]gitserver.Token{}}
	s.Tokens, s.PlatformUser = f, "admin"
	h := s.APIHandler("https://app.garrison.home.test")

	w := apiSend(h, "POST", "alice", "/v1/tokens", `{"name": " laptop "}`)
	var made tokenJSON
	if json.Unmarshal(w.Body.Bytes(), &made); w.Code != 201 || made.Secret != "gt_secret_abcd" || made.Name != "laptop" {
		t.Fatalf("made: %d %s", w.Code, w.Body)
	}
	w = apiGet(h, "alice", "/v1/tokens")
	var list tokensJSON
	if json.Unmarshal(w.Body.Bytes(), &list); w.Code != 200 || len(list.Tokens) != 1 || list.Tokens[0].Secret != "" ||
		list.User != "alice" || !strings.HasPrefix(list.Clone, "https://git.") || strings.Contains(w.Body.String(), "gt_secret") {
		t.Errorf("list: %d %s", w.Code, w.Body)
	}
	if w = apiGet(h, "bob", "/v1/tokens"); !strings.Contains(w.Body.String(), `"tokens":[]`) {
		t.Errorf("bob sees: %s", w.Body)
	}
	if w = apiSend(h, "POST", "alice", "/v1/tokens", `{"name": ""}`); w.Code != 400 {
		t.Errorf("no name: %d %s", w.Code, w.Body)
	}
	if w = apiSend(h, "DELETE", "bob", "/v1/tokens/1", ""); w.Code != 404 {
		t.Errorf("bob deletes alice's: %d %s", w.Code, w.Body)
	}
	if w = apiSend(h, "DELETE", "alice", "/v1/tokens/1", ""); w.Code != 200 || len(f.by["alice"]) != 0 {
		t.Errorf("delete: %d %s", w.Code, w.Body)
	}
	if w = apiSend(h, "POST", "admin", "/v1/tokens", `{"name": "x"}`); w.Code != 403 {
		t.Errorf("the platform's account: %d %s", w.Code, w.Body)
	}
}
