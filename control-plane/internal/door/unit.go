package door

import (
	"context"
	"crypto/hmac"
	"errors"
	"fmt"
	"html"
	"log"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"garrison/control-plane/internal/gitserver"
)

// Apps for their unit's people alone (private: unit in the stack file).
// Traefik asks about those at UnitPath. Whom the login proxy knows gets in
// if they are in the unit, which the app's address names, or a root admin.
// An agent's account is in no unit's members: its browser, which is the
// gateway's, brings a pass, which the gateway makes once it has looked that
// the person the agent works for may see the app. A share link opens such an
// app as any private one.

const (
	// UnitPath is where the door is asked about them.
	UnitPath = "/unit"
	// PassHeader carries a pass. No app sees it (sso-drop-token).
	PassHeader = "X-Garrison-Pass"
	// KeepPass is how long one works: it is made for each request.
	KeepPass = time.Minute
)

// Pass lets a signed-in account into unit's apps for KeepPass. Only who
// holds the key can make one: the gateway.
func Pass(key []byte, unit string, now time.Time) string {
	payload := unit + "." + strconv.FormatInt(now.Add(KeepPass).Unix(), 10)
	return payload + "." + sign(key, "pass."+payload)
}

// passes tells whether v is a pass for unit that still works.
func (d *Door) passes(v, unit string) bool {
	f := strings.Split(v, ".")
	if len(f) != 3 || unit == "" || f[0] != unit || !hmac.Equal([]byte(d.sign("pass."+f[0]+"."+f[1])), []byte(f[2])) {
		return false
	}
	until, err := strconv.ParseInt(f[1], 10, 64)
	return err == nil && d.now().Unix() < until
}

// unitAt is the unit of an address at the installation's domain: the last
// label before it, in todo.<domain> as in api.todo.<domain>.
func (d *Door) unitAt(host string) string {
	name, ok := strings.CutSuffix(host, "."+d.Domain)
	if !ok {
		return ""
	}
	return name[strings.LastIndex(name, ".")+1:]
}

// inUnit lets through whom the login proxy named in its answer, if they may
// open unit's apps; else it answers the visitor itself and says false.
func (d *Door) inUnit(w http.ResponseWriter, r *http.Request, unit string, answer http.Header) bool {
	if d.passes(r.Header.Get(PassHeader), unit) {
		return true
	}
	name := answer.Get("X-Auth-Request-Preferred-Username")
	err := errors.New("nobody can tell who is in a unit")
	ok := false
	if d.People != nil && unit != "" && name != "" {
		ok, err = d.People(r.Context(), unit, name)
	}
	if err != nil {
		log.Printf("door: whether %q is in %q: %v", name, unit, err)
		http.Error(w, "whether you may open this page cannot be checked right now; try again in a moment", http.StatusServiceUnavailable)
		return false
	}
	if !ok {
		notTheirs(w, unit, name)
	}
	return ok
}

// notTheirs is the page for someone with an account who is not in the unit.
func notTheirs(w http.ResponseWriter, unit, name string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusForbidden)
	fmt.Fprintf(w, page, "This page is for the people of "+html.EscapeString(unit),
		"<p>You are signed in as "+html.EscapeString(name)+", who is not one of them. An admin of "+html.EscapeString(unit)+" can add you, or send you a link to this page.</p>")
}

// UnitPeople tells who is in a unit by the Git server, which the gateway
// keeps in line with members.yaml: read again after fresh, so someone taken
// out is out within seconds. While the Git server does not answer, nobody
// comes or goes either, and what was read last holds.
func UnitPeople(git *gitserver.Client, now func() time.Time) func(ctx context.Context, unit, name string) (bool, error) {
	if now == nil {
		now = time.Now
	}
	type known struct {
		at    time.Time
		names []string // a unit's people
		root  bool     // or whether a person is a root admin
	}
	var mu sync.Mutex
	seen := map[string]known{}
	// look is key's entry, read by read when it is old.
	look := func(key string, read func() (known, error)) (known, error) {
		mu.Lock()
		k, ok := seen[key]
		mu.Unlock()
		if ok && now().Sub(k.at) < fresh {
			return k, nil
		}
		n, err := read()
		var e *gitserver.Error
		if errors.As(err, &e) && e.Status == http.StatusNotFound {
			n, err = known{}, nil // no such unit or account: nobody
		}
		if err != nil {
			if ok {
				log.Printf("door: %s, as it was last: %v", key, err)
				return k, nil
			}
			return k, err
		}
		n.at = now()
		mu.Lock()
		if len(seen) >= mostKept {
			clear(seen)
		}
		seen[key] = n
		mu.Unlock()
		return n, nil
	}
	return func(ctx context.Context, unit, name string) (bool, error) {
		ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		u, err := look("unit "+unit, func() (known, error) {
			u, err := git.Unit(ctx, unit)
			if err != nil {
				return known{}, err
			}
			return known{names: append(slices.Clone(u.Admins), u.Members...)}, nil
		})
		if err != nil {
			return false, err
		}
		if slices.ContainsFunc(u.names, func(n string) bool { return strings.EqualFold(n, name) }) {
			return true, nil
		}
		a, err := look("account "+name, func() (known, error) {
			a, err := git.Account(ctx, name)
			if err != nil {
				return known{}, err
			}
			return known{root: a.Root && !a.Locked}, nil
		})
		return a.root, err
	}
}
