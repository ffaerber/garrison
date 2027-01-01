package stack

import (
	"strings"
	"testing"
)

func openStack(t *testing.T, services, envs string) *Stack {
	t.Helper()
	s, err := ParseIn([]byte("source: web\nentrypoint: web\nservices:\n"+services+"environments:\n"+envs), "shop", "web")
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestPrivateIsTrueOrUnit(t *testing.T) {
	for text, want := range map[string]Private{"{}": ForNobody, "{ private: false }": ForNobody, "{ private: true }": ForPeople, "{ private: unit }": ForUnit} {
		if s := openStack(t, "  web: { image: x, port: 80 }\n", "  main: "+text+"\n"); s.Environments["main"].Private != want || s.Environments["main"].SignedIn() != (want != ForNobody) {
			t.Errorf("%s: %q", text, s.Environments["main"].Private)
		}
	}
	for _, text := range []string{"members", "'true'", "1", "units"} {
		if _, err := ParseIn([]byte("entrypoint: web\nservices:\n  web: { image: x, port: 80 }\nenvironments:\n  main: { private: "+text+" }\n"), "shop", "web"); err == nil {
			t.Errorf("private: %s is taken", text)
		}
	}
}

func TestOpenings(t *testing.T) {
	const (
		web = "  web: { image: x, port: 80 }\n"
		db  = "  db: { image: y, port: 5432 }\n"
		api = "  api: { image: y, port: 80, public: api }\n"
	)
	closed := openStack(t, web+db, "  main: { private: true }\n")
	unit := openStack(t, web+db, "  main: { private: unit }\n")
	signup := openStack(t, web+db, "  main: { signin: public }\n")
	open := openStack(t, web+db, "  main: {}\n")
	for name, c := range map[string]struct {
		before, after *Stack
		want          string
	}{
		"a new app behind the sign-in":  {nil, closed, ""},
		"a new app for the unit":        {nil, unit, ""},
		"an app closed to the unit":     {closed, unit, ""},
		"the unit's app, to all people": {unit, closed, "opens web.shop to everyone with an account in Garrison, not only the unit's people"},
		"the unit's app, to everyone":   {unit, open, "opens web.shop to everyone, without an account"},
		"a new app open to everyone":    {nil, open, "opens web.shop to everyone, without an account"},
		"an app opened":                 {closed, open, "opens web.shop to everyone, without an account"},
		"an app opened to sign-ups":     {closed, signup, "opens web.shop to anyone who signs up"},
		"from sign-ups to everyone":     {signup, open, "opens web.shop to everyone, without an account"},
		"from everyone to sign-ups":     {open, signup, ""},
		"an app closed":                 {open, closed, ""},
		"an open app stays open":        {open, open, ""},
		"an app deleted":                {open, nil, ""},
		"another service gets open too": {open, openStack(t, web+api, "  main: {}\n"), "opens api.shop to everyone, without an account"},
		"the previews get open": {closed, openStack(t, web, "  main: { private: true }\n  dev: {}\n"),
			"opens dev-web.shop to everyone, without an account"},
	} {
		if got := strings.Join(Openings(c.before, c.after), "; "); got != c.want {
			t.Errorf("%s: %q, not %q", name, got, c.want)
		}
	}
}
