package home

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"garrison/control-plane/internal/events"
	"garrison/control-plane/internal/secrets"
)

// fakeSecrets: alice manages todo; values are kept to check what was set.
type fakeSecrets struct {
	values map[string]string // ns/name
}

func (f *fakeSecrets) May(_ context.Context, ns, person string) (bool, error) {
	return person == "alice" && ns == "todo", nil
}

func (f *fakeSecrets) Units(ctx context.Context, person string) ([]string, error) {
	if ok, _ := f.May(ctx, "todo", person); ok {
		return []string{"todo"}, nil
	}
	return nil, nil
}

func (f *fakeSecrets) Names(_ context.Context, ns string) ([]string, error) {
	var out []string
	for k := range f.values {
		if n, ok := strings.CutPrefix(k, ns+"/"); ok {
			out = append(out, n)
		}
	}
	slices.Sort(out)
	return out, nil
}

func (f *fakeSecrets) Set(ctx context.Context, ns, name, value, person string) error {
	if ok, _ := f.May(ctx, ns, person); !ok {
		return secrets.ErrForbidden
	}
	if err := secrets.CheckValue(value); err != nil {
		return err
	}
	f.values[ns+"/"+name] = value
	return nil
}

func (f *fakeSecrets) Delete(ctx context.Context, ns, name, person string) error {
	if ok, _ := f.May(ctx, ns, person); !ok {
		return secrets.ErrForbidden
	}
	if _, ok := f.values[ns+"/"+name]; !ok {
		return fmt.Errorf("%w: no %s", secrets.ErrInvalid, name)
	}
	delete(f.values, ns+"/"+name)
	return nil
}

// apiSendFrom is apiSend from the page origin.
func apiSendFrom(h http.Handler, method, who, origin, path, body string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r.Header.Set(UserHeader, who)
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Origin", origin)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func TestTheSecretsRules(t *testing.T) {
	s, m := server()
	f := &fakeSecrets{values: map[string]string{"todo/db-password": "hunter2"}}
	s.Secrets = f
	h := s.APIHandler("https://app.garrison.home.test")

	// alice sees the names, never a value; dave manages none.
	if w := apiGet(h, "alice", "/v1/secrets?ns=todo"); w.Code != 200 || !strings.Contains(w.Body.String(), "db-password") || strings.Contains(w.Body.String(), "hunter2") {
		t.Fatalf("alice: %d %s", w.Code, w.Body)
	}
	if w := apiGet(h, "dave", "/v1/secrets"); strings.Contains(w.Body.String(), "todo") {
		t.Errorf("dave: %s", w.Body)
	}

	// Setting one: the feed has it for the unit's people, never its value.
	if w := apiSend(h, "PUT", "alice", "/v1/secrets/todo/shop-api-key", `{"value":"tok-123"}`); w.Code != 200 || f.values["todo/shop-api-key"] != "tok-123" {
		t.Fatalf("set: %d %v", w.Code, f.values)
	}
	es, _ := m.List(context.Background(), events.Query{Visibility: events.Visibility{All: true}, Kinds: []string{events.KindSecret}})
	if len(es) != 1 || es[0].Actor != "alice" || es[0].Audience != events.AudienceMembers || strings.Contains(es[0].Title+es[0].Detail, "tok-123") {
		t.Errorf("feed: %+v", es)
	}

	// From another site's page, an app's say, nothing is taken.
	for _, o := range []string{"https://todo.home.test", "https://evil.example", "https://garrison.home.test"} {
		if w := apiSendFrom(h, "PUT", "alice", o, "/v1/secrets/todo/x", `{"value":"y"}`); w.Code != http.StatusForbidden {
			t.Errorf("origin %q: %d", o, w.Code)
		}
	}
	if _, ok := f.values["todo/x"]; ok {
		t.Error("a cross-site request was taken")
	}

	// Refusals say why.
	if w := apiSend(h, "PUT", "dave", "/v1/secrets/todo/x", `{"value":"y"}`); w.Code != http.StatusForbidden || !strings.Contains(errorOf(w), "admins") {
		t.Errorf("dave set one: %d %s", w.Code, w.Body)
	}
	if w := apiSend(h, "PUT", "alice", "/v1/secrets/todo/empty", `{"value":""}`); w.Code != http.StatusBadRequest || !strings.Contains(errorOf(w), "empty") {
		t.Errorf("empty value: %d %s", w.Code, w.Body)
	}

	if w := apiSend(h, "DELETE", "alice", "/v1/secrets/todo/db-password", ""); w.Code != 200 {
		t.Errorf("delete: %d %s", w.Code, w.Body)
	}
	if _, ok := f.values["todo/db-password"]; ok {
		t.Error("not deleted")
	}
}

// A site login is the secret login-<name>, its site, username and password
// as JSON; it is never answered back.
func TestASiteLogin(t *testing.T) {
	s, _ := server()
	f := &fakeSecrets{values: map[string]string{}}
	s.Secrets = f
	h := s.APIHandler("https://app.garrison.home.test")
	w := apiSend(h, "POST", "alice", "/v1/secrets/todo/logins", `{"login":"shop","site":"Shop.Example.com/login","username":"alice@shop","password":"pa55 word"}`)
	if w.Code != 200 {
		t.Fatalf("login: %d %s", w.Code, w.Body)
	}
	l, err := secrets.ParseLogin(f.values["todo/login-shop"])
	if err != nil || l.Site != "https://shop.example.com" || l.Username != "alice@shop" || l.Password != "pa55 word" {
		t.Errorf("stored %q: %+v %v", f.values["todo/login-shop"], l, err)
	}
	if body := apiGet(h, "alice", "/v1/secrets?ns=todo").Body.String(); !strings.Contains(body, "login-shop") || strings.Contains(body, "pa55") {
		t.Errorf("the list: %s", body)
	}
	for name, body := range map[string]string{
		"no password":  `{"login":"x","site":"https://a.example","username":"u"}`,
		"a bad site":   `{"login":"x","site":"ftp://a.example","username":"u","password":"p"}`,
		"a bad name":   `{"login":"Shop!","site":"https://a.example","username":"u","password":"p"}`,
		"a user in it": `{"login":"x","site":"https://me:pw@a.example","username":"u","password":"p"}`,
	} {
		if w := apiSend(h, "POST", "alice", "/v1/secrets/todo/logins", body); w.Code != http.StatusBadRequest {
			t.Errorf("%s: %d %s", name, w.Code, w.Body)
		}
	}
	if w := apiSend(h, "POST", "dave", "/v1/secrets/todo/logins", `{"login":"x","site":"https://a.example","username":"u","password":"p"}`); w.Code != http.StatusForbidden {
		t.Errorf("dave: %d", w.Code)
	}
}

func TestLoginFor(t *testing.T) {
	l := secrets.Login{Site: "https://shop.example.com", Username: "u", Password: "p"}
	for u, want := range map[string]bool{
		"https://shop.example.com/login":     true,
		"https://www.shop.example.com/":      true,
		"http://shop.example.com/":           false,
		"https://shop.example.com.evil.org/": false,
		"https://evilshop.example.com/":      false,
		"https://example.com/":               false,
	} {
		if got := l.For(u); got != want {
			t.Errorf("For(%q) = %v", u, got)
		}
	}
}
