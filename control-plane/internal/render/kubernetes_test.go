package render

import (
	"flag"
	"fmt"
	"os"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	"garrison/control-plane/internal/stack"
)

var update = flag.Bool("update", false, "rewrite golden files")

func TestGolden(t *testing.T) {
	data, err := os.ReadFile("../stack/testdata/jellyfin.yaml")
	if err != nil {
		t.Fatal(err)
	}
	s, err := stack.Parse(data)
	if err != nil {
		t.Fatal(err)
	}
	for _, env := range []string{"main", "dev"} {
		t.Run(env, func(t *testing.T) {
			o := Options{Environment: env, Domain: "example.com", DataRoot: "/tank"}
			if env == "main" {
				o.MainAddress = "10.42.0.0/32" // with other machines
			}
			got, err := Kubernetes(s, o)
			if err != nil {
				t.Fatal(err)
			}
			golden := "testdata/jellyfin." + env + ".kubernetes.yaml"
			if *update {
				if err := os.WriteFile(golden, got, 0o644); err != nil {
					t.Fatal(err)
				}
			}
			want, err := os.ReadFile(golden)
			if err != nil {
				t.Fatal(err)
			}
			if string(got) != string(want) {
				t.Errorf("rendered %s differs from %s:\n%s", env, golden, got)
			}
		})
	}
}

// TestAWebAppGolden renders a front end and a back end on one hostname:
// the API's Ingress below /api, its migrations as an init container, a
// worker from the same image with its own command, replicas and readiness.
func TestAWebAppGolden(t *testing.T) {
	data, err := os.ReadFile("../stack/testdata/webapp.yaml")
	if err != nil {
		t.Fatal(err)
	}
	s, err := stack.Parse(data)
	if err != nil {
		t.Fatal(err)
	}
	got, err := Kubernetes(s, Options{Environment: "main", Domain: "example.com", Commit: "0123456789abcdef", IngressKey: "abc123"})
	if err != nil {
		t.Fatal(err)
	}
	golden := "testdata/webapp.main.kubernetes.yaml"
	if *update {
		if err := os.WriteFile(golden, got, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(golden)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(want) {
		t.Errorf("rendered differs from %s:\n%s", golden, got)
	}
}

// TestAJobRunsInItsServicesContainer: a job runs its service's image at
// the environment's commit, with its env and secrets and the job's own,
// without its port, readiness or GPU, its command as written; first it
// waits until the stack's services take its connections (waitForNetwork).
func TestAJobRunsInItsServicesContainer(t *testing.T) {
	data, err := os.ReadFile("../stack/testdata/webapp.yaml")
	if err != nil {
		t.Fatal(err)
	}
	s, err := stack.Parse(data)
	if err != nil {
		t.Fatal(err)
	}
	j := s.Jobs["reindex"]
	j.Command = []string{"sh", "-c", `PGPASSWORD="$(cat /run/secrets/db-password)" shop reindex`}
	j.Env, j.Secrets = map[string]string{"FULL": "1"}, []string{"search-key"}
	out, err := Job(s, Options{Environment: "dev", Domain: "example.com", Commit: "0123456789abcdef"}, "reindex", j, 2)
	if err != nil {
		t.Fatal(err)
	}
	got := string(out)
	for _, want := range []string{"kind: Job", "name: job-reindex", "namespace: app-bakery-dev-web", "garrison.io/job: reindex",
		"image: git.garrison.example.com/bakery/shop-api:0123456789ab", `PGPASSWORD="$$(cat /run/secrets/db-password)" shop reindex`,
		"name: DATABASE_HOST", "name: FULL", "name: db-password", "name: search-key", "restartPolicy: Never",
		"backoffLimit: 1", "activeDeadlineSeconds: 1800", "ttlSecondsAfterFinished: 3600",
		"initContainers:", "image: " + WaitImage, "- api:8081\n", "- db:5432\n", "- web:8080\n", "i=$$((i+1))"} {
		if !strings.Contains(got, want) {
			t.Errorf("the Job lacks %q:\n%s", want, got)
		}
	}
	for _, unwanted := range []string{"readinessProbe", "containerPort", "args:", "garrison.io/stack"} {
		if strings.Contains(got, unwanted) {
			t.Errorf("the Job has %q:\n%s", unwanted, got)
		}
	}
}

// TestAJobHasItsServicesIngressKey: a job of a service reached through the
// sign-in may call the environment as people do, so it gets the key the
// service gets; one in a public environment, or of its own image, none.
func TestAJobHasItsServicesIngressKey(t *testing.T) {
	data, err := os.ReadFile("../stack/testdata/webapp.yaml")
	if err != nil {
		t.Fatal(err)
	}
	s, err := stack.Parse(data)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		env  string
		job  stack.Job
		want bool
	}{
		{"main", s.Jobs["reindex"], true},
		{"dev", s.Jobs["reindex"], false},
		{"main", stack.Job{Image: "busybox:1", Command: []string{"true"}}, false},
	} {
		out, err := Job(s, Options{Environment: c.env, Domain: "example.com", Commit: "0123456789abcdef", IngressKey: "k3y"}, "e2e", c.job, 1)
		if err != nil {
			t.Fatal(err)
		}
		if got := strings.Contains(string(out), IngressKeyEnv); got != c.want {
			t.Errorf("%s, %+v: key %v, want %v:\n%s", c.env, c.job, got, c.want, out)
		}
	}
}

// TestAVMGolden renders a stack with a VM: a VirtualMachine in place of a
// Deployment, its disks' claims asking for their size, the boot disk's
// naming the image CDI copies in.
func TestAVMGolden(t *testing.T) {
	data, err := os.ReadFile("../stack/testdata/desktop.yaml")
	if err != nil {
		t.Fatal(err)
	}
	s, err := stack.Parse(data)
	if err != nil {
		t.Fatal(err)
	}
	got, err := Kubernetes(s, Options{Environment: "main", Domain: "example.com", DataRoot: "/tank"})
	if err != nil {
		t.Fatal(err)
	}
	golden := "testdata/desktop.main.kubernetes.yaml"
	if *update {
		if err := os.WriteFile(golden, got, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(golden)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(want) {
		t.Errorf("rendered desktop differs from %s:\n%s", golden, got)
	}
	for _, w := range []string{"kind: VirtualMachine", "cores: 2", "guest: 512Mi", "kind: DataVolume", "url: https://download.cirros-cloud.net/", "volumeName: desktop.lab.root", "storage: 5Gi", "dataVolume:\n            name: data-root", "claimName: data-data"} {
		if !strings.Contains(string(got), w) {
			t.Errorf("no %q in:\n%s", w, got)
		}
	}
	if strings.Count(string(got), "kind: Deployment") != 1 {
		t.Errorf("want one Deployment, for the container only:\n%s", got)
	}
}

func TestSwarmErrors(t *testing.T) {
	s, err := stack.Parse([]byte("stack: a\nunit: n\nentrypoint: w\nservices:\n  w: { image: i:1, port: 1 }\nenvironments:\n  main: {}\n"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Kubernetes(s, Options{Environment: "dev", Domain: "example.com"}); err == nil {
		t.Error("unknown environment accepted")
	}
	if _, err := Kubernetes(s, Options{Environment: "main"}); err == nil {
		t.Error("missing domain accepted")
	}
}

// The placeholders are filled in with or without spaces inside the braces:
// the stack's check counts both as {{commit}}.
func TestImagePlaceholders(t *testing.T) {
	for image, want := range map[string]string{
		"{{registry}}/homepage/todo:{{commit}}":     "git.garrison.example.com/homepage/todo:aaaaaaaaaaaa",
		"{{ registry }}/homepage/todo:{{ commit }}": "git.garrison.example.com/homepage/todo:aaaaaaaaaaaa",
		"postgres:19-alpine":                        "postgres:19-alpine",
	} {
		if got := Image(image, "example.com", "aaaaaaaaaaaa1111"); got != want {
			t.Errorf("Image(%q) = %q, want %q", image, got, want)
		}
	}
	// Another repo's commit, a front end's beside its back end's: known, it
	// is filled in; not known, it stays, and the deployer waits.
	commits := map[string]string{"shop-web": "bbbbbbbbbbbb2222"}
	for image, want := range map[string]string{
		"{{registry}}/bakery/shop-web:{{commit:shop-web}}":   "git.garrison.example.com/bakery/shop-web:bbbbbbbbbbbb",
		"{{registry}}/bakery/shop-web:{{ commit:shop-web }}": "git.garrison.example.com/bakery/shop-web:bbbbbbbbbbbb",
		"{{registry}}/bakery/shop-api:{{commit}}":            "git.garrison.example.com/bakery/shop-api:aaaaaaaaaaaa",
		"{{registry}}/bakery/other:{{commit:other}}":         "git.garrison.example.com/bakery/other:{{commit:other}}",
	} {
		if got := ImageWith(image, "example.com", "aaaaaaaaaaaa1111", commits); got != want {
			t.Errorf("ImageWith(%q) = %q, want %q", image, got, want)
		}
	}
}

// A private environment's routed services get the ingress key, and Traefik
// puts it into every request it passes on after the sign-in; a public
// environment and an internal service get neither.
func TestTheIngressKeyOfPrivateEnvironments(t *testing.T) {
	s, err := stack.Parse([]byte(`stack: todo
unit: homepage
entrypoint: web
services:
  web: { image: "todo:1", port: 8080, env: { MODE: "x" } }
  api: { image: "todo:1", port: 8081, public: api }
  db: { image: "postgres:19-alpine", env: { POSTGRES_PASSWORD_FILE: /run/secrets/db } }
environments:
  main: { private: true }
  dev: {}
`))
	if err != nil {
		t.Fatal(err)
	}
	// objects: the rendered documents, by kind and name.
	render := func(env string) map[string]map[string]any {
		t.Helper()
		out, err := Kubernetes(s, Options{Environment: env, Domain: "example.com", IngressKey: "abc123"})
		if err != nil {
			t.Fatal(err)
		}
		objs := map[string]map[string]any{}
		dec := yaml.NewDecoder(strings.NewReader(string(out)))
		for {
			var o map[string]any
			if dec.Decode(&o) != nil {
				break
			}
			objs[o["kind"].(string)+"/"+o["metadata"].(map[string]any)["name"].(string)] = o
		}
		return objs
	}
	envOf := func(objs map[string]map[string]any, svc string) map[string]string {
		d := objs["Deployment/"+svc]
		c := d["spec"].(map[string]any)["template"].(map[string]any)["spec"].(map[string]any)["containers"].([]any)[0].(map[string]any)
		out := map[string]string{}
		list, _ := c["env"].([]any)
		for _, e := range list {
			m := e.(map[string]any)
			out[m["name"].(string)] = m["value"].(string)
		}
		return out
	}
	private := render("main")
	for svc, host := range map[string]string{"web": "todo.homepage", "api": "api.homepage"} {
		ing := private["Ingress/"+svc]
		ann := ing["metadata"].(map[string]any)["annotations"].(map[string]any)
		mw := private["Middleware/"+svc+"-ingress"]
		cors := ""
		if svc == "api" { // the page calls it: allowed before the sign-in, for it alone
			cors = "app-homepage-todo-api-cors@kubernetescrd,"
			h := private["Middleware/api-cors"]["spec"].(map[string]any)["headers"].(map[string]any)
			if fmt.Sprint(h["accessControlAllowOriginList"]) != "[https://todo.homepage.example.com]" || h["accessControlAllowCredentials"] != true {
				t.Errorf("who may call the api: %v", h)
			}
		}
		if envOf(private, svc)[IngressKeyEnv] != "abc123" || mw == nil ||
			mw["spec"].(map[string]any)["headers"].(map[string]any)["customRequestHeaders"].(map[string]any)["X-Garrison-Ingress"] != "abc123" ||
			ann["traefik.ingress.kubernetes.io/router.middlewares"] != cors+"sso-app@file,app-homepage-todo-"+svc+"-ingress@kubernetescrd" {
			t.Errorf("%s: env %v, ingress %v, middleware %v", svc, envOf(private, svc), ing, mw)
		}
		rules := ing["spec"].(map[string]any)["rules"].([]any)
		if rules[0].(map[string]any)["host"] != host+".example.com" {
			t.Errorf("%s: rules %v", svc, rules)
		}
	}
	if envOf(private, "web")["MODE"] != "x" {
		t.Errorf("web lost its own environment: %v", envOf(private, "web"))
	}
	if _, has := envOf(private, "db")[IngressKeyEnv]; has {
		t.Error("an internal service got the key")
	}
	if private["Ingress/db"] != nil {
		t.Error("an internal service is routed")
	}
	public := render("dev")
	for name := range public {
		if strings.HasPrefix(name, "Middleware/") && name != "Middleware/api-cors" {
			t.Errorf("a public environment has %s", name)
		}
	}
	for _, svc := range []string{"web", "api", "db"} {
		if _, has := envOf(public, svc)[IngressKeyEnv]; has {
			t.Errorf("%s of a public environment got the key", svc)
		}
	}
	if public["Namespace/app-homepage-dev-todo"] == nil {
		t.Errorf("dev is not in its own namespace: %v", public)
	}
}

// A long stack name still makes a namespace name of at most 63 characters.
func TestNamespaceOf(t *testing.T) {
	if got := NamespaceOf("todo"); got != "app-todo" {
		t.Errorf("NamespaceOf(todo) = %q", got)
	}
	long := strings.Repeat("a", 63)
	if got := NamespaceOf(long); len(got) > 63 || got == NamespaceOf(long[:62]+"b") {
		t.Errorf("NamespaceOf(long) = %q", got)
	}
}

func TestMembersInEnv(t *testing.T) {
	s, err := stack.ParseIn([]byte("entrypoint: web\nservices:\n  web: { image: x/y:1, port: 80, env: { WRITERS: \"{{members}}\", OTHER: plain } }\nenvironments:\n  main: {}\n"), "media", "files")
	if err != nil {
		t.Fatal(err)
	}
	out, err := Kubernetes(s, Options{Environment: "main", Domain: "home.test", Members: []string{"alice", "bob"}})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(out), "name: WRITERS\n              value: alice,bob") || !strings.Contains(string(out), "value: plain") {
		t.Errorf("%s", out)
	}
}

func TestAnotherUnitsShare(t *testing.T) {
	if got := ShareClaim("downloads/movies"); got != "share-downloads-movies" {
		t.Errorf("claim %q", got)
	}
	if got := ShareClaim("media"); got != "share-media" {
		t.Errorf("claim %q", got)
	}
}

// With the unit's certificate, every ingress names it for its address.
func TestIngressesNameTheUnitsCertificate(t *testing.T) {
	s, err := stack.ParseIn([]byte("entrypoint: web\nservices:\n  web: { image: x/y:1, port: 80 }\n  api: { image: x/api:1, port: 81, public: api }\nenvironments:\n  main: {}\n"), "animalfacts", "filebrowser")
	if err != nil {
		t.Fatal(err)
	}
	out, err := Kubernetes(s, Options{Environment: "main", Domain: "home.test", TLS: &Cert{Chain: []byte("c"), Key: []byte("k")}})
	if err != nil {
		t.Fatal(err)
	}
	for _, host := range []string{"filebrowser.animalfacts.home.test", "api.animalfacts.home.test"} {
		if !strings.Contains(string(out), "- hosts:\n        - "+host+"\n      secretName: "+TLSSecret) {
			t.Errorf("no certificate for %s:\n%s", host, out)
		}
	}
	if strings.Contains(string(out), "tls.key") {
		t.Error("the key is in the manifests")
	}
}

// With Let's Encrypt, every ingress asks Traefik's resolver for the unit's
// certificate, of the same names, and names no Secret.
func TestIngressesAskForTheUnitsCertificate(t *testing.T) {
	s, err := stack.ParseIn([]byte("entrypoint: web\nservices:\n  web: { image: x/y:1, port: 80 }\n  api: { image: x/api:1, port: 81, public: api }\nenvironments:\n  main: {}\n"), "animalfacts", "filebrowser")
	if err != nil {
		t.Fatal(err)
	}
	out, err := Kubernetes(s, Options{Environment: "main", Domain: "home.test", CertResolver: ACMEResolver})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"traefik.ingress.kubernetes.io/router.tls.certresolver: " + ACMEResolver,
		"traefik.ingress.kubernetes.io/router.tls.domains.0.main: animalfacts.home.test",
		"traefik.ingress.kubernetes.io/router.tls.domains.0.sans: '*.animalfacts.home.test'",
		"- hosts:\n        - api.animalfacts.home.test\n",
	} {
		if !strings.Contains(string(out), want) {
			t.Errorf("no %q in:\n%s", want, out)
		}
	}
	if strings.Contains(string(out), "secretName") {
		t.Errorf("an ingress names a Secret:\n%s", out)
	}
}

// With signin: public, the routes are behind the realm public's sign-in,
// with the ingress key as for a private environment.
func TestPublicSigninEnvironments(t *testing.T) {
	s, err := stack.Parse([]byte("stack: shop\nunit: homepage\nentrypoint: web\nservices:\n  web: { image: \"shop:1\", port: 8080 }\nenvironments:\n  main: { signin: public }\n"))
	if err != nil {
		t.Fatal(err)
	}
	out, err := Kubernetes(s, Options{Environment: "main", Domain: "example.com", IngressKey: "abc123"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(out), "router.middlewares: sso-public@file,app-homepage-shop-web-ingress@kubernetescrd") {
		t.Errorf("not behind the public sign-in with its key:\n%s", out)
	}
	if strings.Contains(string(out), "sso-app@file") {
		t.Errorf("behind Garrison's people's sign-in:\n%s", out)
	}
}

// The app web answers at the unit's own name too, on main.
func TestTheShortAddress(t *testing.T) {
	s, err := stack.ParseIn([]byte("entrypoint: web\nservices:\n  web: { image: a:1, port: 80 }\nenvironments:\n  main: { private: true }\n  dev: { private: true }\nsource: app\n"), "todo", "web")
	if err != nil {
		t.Fatal(err)
	}
	for env, want := range map[string]string{"main": "- web.todo.home.test\n        - todo.home.test\n", "dev": "- dev-web.todo.home.test\n"} {
		out, err := Kubernetes(s, Options{Environment: env, Domain: "home.test", TLS: &Cert{Chain: []byte("c"), Key: []byte("k")}})
		if err != nil || !strings.Contains(string(out), want) {
			t.Errorf("%s: no %q (%v) in\n%s", env, want, err, out)
		}
		if n := strings.Count(string(out), "- host: "); n != strings.Count(want, "- ") {
			t.Errorf("%s: %d addresses", env, n)
		}
	}
}
