package render

import (
	"slices"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	"garrison/control-plane/internal/stack"
)

// An app with a domain of its own answers there, with a certificate for it
// and the same sign-in; its variables name the new address, its back end
// lets pages from there call it, and its page's old address leads there.
func TestAnAppAtItsOwnDomain(t *testing.T) {
	s, err := stack.ParseIn([]byte(`source: web
entrypoint: page
services:
  page: { image: "x/y:1", port: 80, env: { API: "{{url:back}}", ME: "{{url}}", FROM: "{{origins}}" } }
  back: { image: "x/y:1", port: 80, public: scores }
environments:
  main: { private: true }
  dev: { private: true }
`), "todo", "game")
	if err != nil {
		t.Fatal(err)
	}
	objects := func(env string) map[string]map[string]any {
		out, err := Kubernetes(s, Options{Environment: env, Domain: "home.test", IngressKey: "abc", CertResolver: ACMEResolver,
			Domains: &stack.Domains{Domains: []stack.OwnDomain{{Domain: "firstdomain.test", App: "game"}}}})
		if err != nil {
			t.Fatal(err)
		}
		if env != "main" && strings.Contains(string(out), "firstdomain") {
			t.Errorf("%s has the domain", env)
		}
		m := map[string]map[string]any{}
		for dec := yaml.NewDecoder(strings.NewReader(string(out))); ; {
			var o map[string]any
			if dec.Decode(&o) != nil {
				break
			}
			m[o["kind"].(string)+"/"+o["metadata"].(map[string]any)["name"].(string)] = o
		}
		return m
	}
	objects("dev")
	m := objects("main")
	ann := func(name string) map[string]any {
		o := m["Ingress/"+name]
		if o == nil {
			t.Fatalf("no Ingress %s", name)
		}
		return o["metadata"].(map[string]any)["annotations"].(map[string]any)
	}
	const mw, cr, main0 = "traefik.ingress.kubernetes.io/router.middlewares", "traefik.ingress.kubernetes.io/router.tls.certresolver", "traefik.ingress.kubernetes.io/router.tls.domains.0.main"
	own := ann("page-own")
	if own[cr] != OwnResolver || own[main0] != nil || !strings.Contains(own[mw].(string), SSOMiddleware) || !strings.Contains(own[mw].(string), "page-ingress") {
		t.Errorf("page-own: %v", own)
	}
	if old := ann("page"); old[mw] != "app-todo-game-page-moved@kubernetescrd" || old[cr] != ACMEResolver {
		t.Errorf("page: %v", old)
	}
	if back := ann("back"); strings.Contains(back[mw].(string), "moved") {
		t.Errorf("the back end's old address moved: %v", back)
	}
	host := func(name string) any {
		return m["Ingress/"+name]["spec"].(map[string]any)["rules"].([]any)[0].(map[string]any)["host"]
	}
	if host("page-own") != "firstdomain.test" || host("back-own") != "scores.firstdomain.test" || host("page") != "game.todo.home.test" {
		t.Errorf("hosts %v, %v, %v", host("page-own"), host("back-own"), host("page"))
	}
	pod := m["Deployment/page"]["spec"].(map[string]any)["template"].(map[string]any)["spec"].(map[string]any)["containers"].([]any)[0].(map[string]any)
	env := map[string]string{}
	for _, v := range pod["env"].([]any) {
		e := v.(map[string]any)
		env[e["name"].(string)] = e["value"].(string)
	}
	if env["API"] != "https://scores.firstdomain.test/" || env["ME"] != "https://firstdomain.test/" || env["FROM"] != "https://firstdomain.test,https://game.todo.home.test" {
		t.Errorf("env %v", env)
	}
	cors := m["Middleware/back-cors"]["spec"].(map[string]any)["headers"].(map[string]any)["accessControlAllowOriginList"].([]any)
	if !slices.Contains(cors, any("https://firstdomain.test")) {
		t.Errorf("cors %v", cors)
	}
}

// An app for its unit's people asks the door for them at each of its
// addresses, an own domain's too, and is never behind less.
func TestAnAppForItsUnit(t *testing.T) {
	for private, want := range map[string]string{"unit": SSOUnitMiddleware, "true": SSOMiddleware} {
		s, err := stack.ParseIn([]byte("entrypoint: page\nservices:\n  page: { image: \"x/y:1\", port: 80 }\n  back: { image: \"x/y:1\", port: 80, public: api }\nenvironments:\n  main: { private: "+private+" }\n"), "todo", "web")
		if err != nil {
			t.Fatal(err)
		}
		out, err := Kubernetes(s, Options{Environment: "main", Domain: "home.test", IngressKey: "abc", CertResolver: ACMEResolver,
			Domains: &stack.Domains{Domains: []stack.OwnDomain{{Domain: "firstdomain.test"}}}})
		if err != nil {
			t.Fatal(err)
		}
		signed := 0
		for dec := yaml.NewDecoder(strings.NewReader(string(out))); ; {
			var o map[string]any
			if dec.Decode(&o) != nil {
				break
			}
			if o["kind"] != "Ingress" {
				continue
			}
			meta := o["metadata"].(map[string]any)
			mw, _ := meta["annotations"].(map[string]any)["traefik.ingress.kubernetes.io/router.middlewares"].(string)
			if strings.Contains(mw, "moved") {
				continue // leads to the address that is checked
			}
			if signed++; !strings.Contains(mw, want) {
				t.Errorf("private: %s, %v: %q", private, meta["name"], mw)
			}
		}
		if signed < 3 {
			t.Errorf("private: %s: %d addresses", private, signed)
		}
	}
}
