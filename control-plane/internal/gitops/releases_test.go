package gitops

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"garrison/control-plane/internal/events"
)

func TestNewer(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want bool
	}{
		{"v0.14.0", "", true},
		{"v0.14.0", "v0.13.9", true},
		{"v0.14.0", "v0.14.0", false},
		{"v0.9.0", "v0.10.0", false},
		{"v1.0.0", "v0.99.99", true},
		{"latest", "", false},
		{"v1.0", "", false},
	} {
		if got := newer(c.a, c.b); got != c.want {
			t.Errorf("newer(%q, %q) = %v", c.a, c.b, got)
		}
	}
}

// tgz packs files (path: content; a path ending in * is executable).
func tgz(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	tw := tar.NewWriter(zw)
	for _, name := range sortedKeysOf(files) {
		mode := int64(0o644)
		p := name
		if strings.HasSuffix(p, "*") {
			p, mode = strings.TrimSuffix(p, "*"), 0o755
		}
		tw.WriteHeader(&tar.Header{Name: p, Mode: mode, Size: int64(len(files[name])), Typeflag: tar.TypeReg})
		tw.Write([]byte(files[name]))
	}
	tw.Close()
	zw.Close()
	return buf.Bytes()
}

func sortedKeysOf(m map[string]string) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

// A release holds files of repos only: nothing outside its directory, no
// .git, no links.
func TestUnpackTakesOnlyFilesOfRepos(t *testing.T) {
	got, err := unpack(tgz(t, map[string]string{"./grafana/kubernetes.yaml": "a", "./gitea/configure.sh*": "b"}))
	if err != nil || string(got["grafana"]["kubernetes.yaml"].data) != "a" || got["gitea"]["configure.sh"].mode != 0o755 {
		t.Fatalf("%v %v", got, err)
	}
	for _, bad := range []string{"../etc/passwd", "grafana/../../x", "grafana/.git/config", "top.txt", "Bad_Name/x"} {
		if _, err := unpack(tgz(t, map[string]string{bad: "x"})); err == nil {
			t.Errorf("%s was taken", bad)
		}
	}
}

// The image tags a repo's build set stay; other images are the release's.
func TestKeepTags(t *testing.T) {
	old := []byte("image: git.${DOMAIN}/garrison/control-plane:abc123\nimage: git.${DOMAIN}/garrison/app:abc123\n")
	new := []byte("image: git.${DOMAIN}/garrison/control-plane:bootstrap\nimage: git.${DOMAIN}/garrison/app:bootstrap\nimage: git.${DOMAIN}/garrison/files:bootstrap\nimage: docker.io/grafana/grafana:12.1.0\n")
	want := "image: git.${DOMAIN}/garrison/control-plane:abc123\nimage: git.${DOMAIN}/garrison/app:abc123\nimage: git.${DOMAIN}/garrison/files:bootstrap\nimage: docker.io/grafana/grafana:12.1.0\n"
	if got := string(keepTags(old, new)); got != want {
		t.Errorf("got\n%s", got)
	}
}

// releaseFake is Gitea and a release's web server, with git as a fake that
// keeps what each push would send.
type releaseFake struct {
	mu       sync.Mutex
	t        *testing.T
	from     string                       // releases.yaml's from; "" for no file
	tags     []string                     // garrison/control-plane's
	repos    map[string]bool              // which exist
	upstream map[string]map[string]string // each repo's branch upstream
	merged   map[string]bool              // main already holds upstream
	pushed   map[string]map[string]string // what was pushed to upstream
	created  []string
	pulls    []string // repos with a pull request opened
	patched  []string // repos whose open pull request was renamed
	open     map[string]bool
	tagged   []string
	release  release
	tarball  []byte
	events   []events.Event
}

func (f *releaseFake) Record(_ context.Context, e events.Event) { f.events = append(f.events, e) }

func (f *releaseFake) api(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	p := strings.TrimPrefix(r.URL.Path, "/api/v1")
	switch {
	case r.URL.Path == "/latest/download/release.json":
		json.NewEncoder(w).Encode(f.release)
	case r.URL.Path == "/download/"+f.release.Version+"/repos.tar.gz":
		w.Write(f.tarball)
	case p == "/repos/garrison/config/raw/releases.yaml":
		if f.from == "" {
			http.NotFound(w, r)
			return
		}
		io.WriteString(w, "from: "+f.from+"\n")
	case p == "/repos/garrison/control-plane/tags" && r.Method == http.MethodGet:
		var out []map[string]string
		for _, t := range f.tags {
			out = append(out, map[string]string{"name": t})
		}
		json.NewEncoder(w).Encode(out)
	case p == "/repos/garrison/control-plane/tags":
		var b map[string]string
		json.NewDecoder(r.Body).Decode(&b)
		f.tagged = append(f.tagged, b["tag_name"]+"@"+b["target"])
		w.WriteHeader(http.StatusCreated)
	case p == "/orgs/garrison/repos" && r.Method == http.MethodPost:
		var b map[string]any
		json.NewDecoder(r.Body).Decode(&b)
		f.created = append(f.created, b["name"].(string))
		f.repos[b["name"].(string)] = true
		w.WriteHeader(http.StatusCreated)
	case strings.HasSuffix(p, "/pulls") && r.Method == http.MethodPost:
		f.pulls = append(f.pulls, strings.Split(p, "/")[3])
		w.WriteHeader(http.StatusCreated)
	case strings.HasSuffix(p, "/pulls"):
		repo := strings.Split(p, "/")[3]
		var out []any
		if f.open[repo] {
			out = append(out, map[string]any{"number": 7, "html_url": "x", "head": map[string]string{"ref": "upstream"}, "base": map[string]string{"ref": "main"}})
		}
		json.NewEncoder(w).Encode(out)
	case strings.Contains(p, "/pulls/") && r.Method == http.MethodPatch:
		f.patched = append(f.patched, strings.Split(p, "/")[3])
	case strings.HasPrefix(p, "/repos/garrison/") && strings.Count(p, "/") == 3:
		if !f.repos[strings.Split(p, "/")[3]] {
			http.NotFound(w, r)
			return
		}
		io.WriteString(w, "{}")
	default:
		f.t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
		http.NotFound(w, r)
	}
}

// run is git: a clone holds the repo's upstream; a push keeps the tree.
func (f *releaseFake) run(_ context.Context, _ []string, _ []byte, name string, args ...string) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if name != "git" {
		return nil, nil
	}
	dir := ""
	if i := slices.Index(args, "-C"); i >= 0 {
		dir = args[i+1]
	}
	repo := filepath.Base(dir)
	switch {
	case slices.Contains(args, "clone"):
		dir = args[len(args)-1]
		os.MkdirAll(filepath.Join(dir, ".git"), 0o755)
		for p, c := range f.upstream[filepath.Base(dir)] {
			os.WriteFile(filepath.Join(dir, p), []byte(c), 0o644)
		}
	case slices.Contains(args, "push"):
		tree := map[string]string{}
		filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
			if d.IsDir() {
				if d.Name() == ".git" {
					return filepath.SkipDir
				}
				return nil
			}
			b, _ := os.ReadFile(p)
			rel, _ := filepath.Rel(dir, p)
			tree[rel] = string(b)
			return nil
		})
		f.pushed[repo] = tree
	case slices.Contains(args, "diff"):
		return nil, errors.New("exit status 1") // something changed
	case slices.Contains(args, "merge-base"):
		if f.merged[repo] {
			return nil, nil
		}
		return nil, errors.New("exit status 1")
	}
	return nil, nil
}

func releaseSetup(t *testing.T, files map[string]string, version string) (*Config, *releaseFake) {
	t.Helper()
	f := &releaseFake{t: t, repos: map[string]bool{"control-plane": true, "grafana": true},
		upstream: map[string]map[string]string{
			"control-plane": {"kubernetes.yaml": "image: git.${DOMAIN}/garrison/control-plane:abc123\n"},
			"grafana":       {"kubernetes.yaml": "kind: old\n", "old.json": "{}"},
		},
		merged: map[string]bool{}, pushed: map[string]map[string]string{}, open: map[string]bool{}}
	f.tarball = tgz(t, files)
	sum := sha256.Sum256(f.tarball)
	f.release = release{Version: version, SHA256: hex.EncodeToString(sum[:])}
	srv := httptest.NewServer(http.HandlerFunc(f.api))
	t.Cleanup(srv.Close)
	f.from = srv.URL
	dir := t.TempDir()
	pw := filepath.Join(dir, "pw")
	os.WriteFile(pw, []byte("secret\n"), 0o600)
	c := &Config{Domain: "example.com", GiteaURL: srv.URL, User: "admin", PasswordFile: pw,
		Org: "garrison", WorkDir: filepath.Join(dir, "work"), Run: f.run, Events: f}
	if err := c.prepare(); err != nil {
		t.Fatal(err)
	}
	return c, f
}

var releaseFiles = map[string]string{
	"./control-plane/kubernetes.yaml": "image: git.${DOMAIN}/garrison/control-plane:bootstrap\n",
	"./grafana/kubernetes.yaml":       "kind: new\n",
	"./kubevirt/kubernetes.yaml":      "kind: KubeVirt\n",
}

// A new release goes onto each repo's upstream, as released but with the
// image tags its build set; a repo new in it is created; each gets a pull
// request into main, the version a tag, and the feed is told.
func TestANewReleaseIsProposedToEachRepo(t *testing.T) {
	c, f := releaseSetup(t, releaseFiles, "v0.14.0")
	f.tags = []string{"v0.13.2", "v0.9.0"}
	f.merged["control-plane"] = true // its upstream held this already
	if err := c.takeRelease(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := f.pushed["control-plane"]["kubernetes.yaml"]; got != "image: git.${DOMAIN}/garrison/control-plane:abc123\n" {
		t.Errorf("control-plane's tag: %q", got)
	}
	if g := f.pushed["grafana"]; g["kubernetes.yaml"] != "kind: new\n" || g["old.json"] != "" {
		t.Errorf("grafana: %v", g)
	}
	if !slices.Equal(f.created, []string{"kubevirt"}) || !slices.Equal(f.pulls, []string{"grafana", "kubevirt"}) {
		t.Errorf("created %v, pull requests %v", f.created, f.pulls)
	}
	if !slices.Equal(f.tagged, []string{"v0.14.0@upstream"}) {
		t.Errorf("tagged %v", f.tagged)
	}
	if len(f.events) != 1 || f.events[0].Status != events.StatusWaiting || !strings.Contains(f.events[0].Title, "grafana, kubevirt") {
		t.Errorf("events %+v", f.events)
	}
	// Taken: the next look does nothing.
	f.tags = append(f.tags, "v0.14.0")
	f.pulls = nil
	if err := c.takeRelease(context.Background()); err != nil || f.pulls != nil {
		t.Errorf("again: %v %v", f.pulls, err)
	}
}

// A release while the last one's pull request is still open moves it on.
func TestAnOpenReleasePullRequestIsMovedOn(t *testing.T) {
	c, f := releaseSetup(t, releaseFiles, "v0.15.0")
	f.tags = []string{"v0.14.0"}
	f.open["grafana"] = true
	if err := c.takeRelease(context.Background()); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(f.patched, "grafana") || slices.Contains(f.pulls, "grafana") {
		t.Errorf("patched %v, opened %v", f.patched, f.pulls)
	}
}

// Nothing is taken without releases.yaml, from an older release, or from
// a tarball that is not the one release.json names.
func TestWhatIsNotTaken(t *testing.T) {
	c, f := releaseSetup(t, releaseFiles, "v0.14.0")
	from := f.from
	f.from = ""
	if err := c.takeRelease(context.Background()); err != nil || len(f.pushed) > 0 {
		t.Errorf("without releases.yaml: %v %v", f.pushed, err)
	}
	f.from = from
	f.tags = []string{"v0.14.0"}
	if err := c.takeRelease(context.Background()); err != nil || len(f.pushed) > 0 {
		t.Errorf("the same version: %v %v", f.pushed, err)
	}
	f.tags = nil
	sum := f.release.SHA256
	f.release.SHA256 = strings.Repeat("0", 64)
	if err := c.takeRelease(context.Background()); err == nil || !strings.Contains(err.Error(), "sha256") || len(f.pushed) > 0 {
		t.Errorf("a wrong checksum: %v %v", f.pushed, err)
	}
	// releasesDue tells the feed once, not at every look, and tries a
	// failed look again soon.
	now := time.Now()
	c.releasesDue(context.Background(), now)
	c.releasesDue(context.Background(), now.Add(ReleaseRetry/2)) // too soon: no look
	c.releasesDue(context.Background(), now.Add(ReleaseRetry))
	f.release.SHA256 = sum
	c.releasesDue(context.Background(), now.Add(ReleaseRetry*3/2)) // too soon: no look
	if len(f.pushed) > 0 {
		t.Errorf("looked again too soon: %v", f.pushed)
	}
	c.releasesDue(context.Background(), now.Add(2*ReleaseRetry))
	if len(f.pushed) == 0 {
		t.Error("a failed look is not tried again")
	}
	failed := 0
	for _, e := range f.events {
		if e.Status == events.StatusFailed {
			failed++
		}
	}
	if failed != 1 {
		t.Errorf("%d failures told: %+v", failed, f.events)
	}
}
