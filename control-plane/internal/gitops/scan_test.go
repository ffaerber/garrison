package gitops

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"garrison/control-plane/internal/events"
)

const (
	digestA = "sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	digestB = "sha256:bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
)

// scanLine is a line of the scanner's: the first nine fields, and the last
// three (kind, list, distribution) where they matter.
func scanLine(f ...string) string {
	if len(f) == 9 {
		f = append(f, "go-module", "github:language:go", "alpine ")
	}
	return scanMark + "\t" + strings.Join(f, "\t") + "\n"
}

var scanPods = `{"items": [
  {"metadata": {"name": "g", "namespace": "garrison", "labels": {"garrison.io/stack": "grafana"}},
   "status": {"containerStatuses": [{"name": "grafana", "image": "docker.io/grafana/grafana:13.4.0", "imageID": "docker.io/grafana/grafana@` + digestA + `"}]}},
  {"metadata": {"name": "a", "namespace": "app-todo-todo", "labels": {"garrison.unit": "todo", "garrison.io/stack": "todo.todo"}},
   "status": {"containerStatuses": [{"name": "web", "image": "git.garrison.example.com/todo/app:1", "imageID": "git.garrison.example.com/todo/app@` + digestB + `"},
     {"name": "local", "image": "x", "imageID": "sha256:cc"}]}},
  {"metadata": {"name": "a2", "namespace": "app-todo-todo", "labels": {"garrison.unit": "todo", "garrison.io/stack": "todo.todo"}},
   "status": {"containerStatuses": [{"name": "web", "image": "git.garrison.example.com/todo/app:1", "imageID": "git.garrison.example.com/todo/app@` + digestB + `"}]}}]}`

// What runs is scanned by digest, each image once, in a job without rights;
// what is urgent is told to the unit it concerns, once.
func TestScan(t *testing.T) {
	c, _ := setup(t)
	os.MkdirAll(c.WorkDir, 0o755)
	var scopes []string
	git := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		scopes = append(scopes, r.URL.Query()["scope"]...)
		w.Write([]byte(`{"token": "short-lived"}`))
	}))
	defer git.Close()
	c.GitURL, c.HTTP, c.password, c.Scanner = git.URL, git.Client(), "platform-key", "scanner@sha256:1"
	seen := &feed{}
	c.Events = seen
	results := map[string]string{
		digestA: scanLine("GHSA-1", "High", "fixed", "2.0", "libfoo", "1.0", "0", "0.001", "CVE-1") +
			scanLine("CVE-2", "Medium", "not-fixed", "", "libbar", "1.0", "1", "0.4", "") + scanMark + "-END\n",
		digestB: scanLine("CVE-3", "Critical", "fixed", "3", "openssl", "2", "0", "0.01", "CVE-3") +
			scanLine("CVE-3", "Critical", "fixed", "3", "openssl", "2", "0", "0.01", "CVE-3") + scanMark + "-END\n",
	}
	jobs, last := map[string]string{}, ""
	c.Run = func(_ context.Context, _ []string, in []byte, name string, args ...string) ([]byte, error) {
		cmd := strings.Join(args, " ")
		switch {
		case strings.HasPrefix(cmd, "get pods"):
			return []byte(scanPods), nil
		case args[0] == "apply" && strings.Contains(string(in), `"kind":"Job"`):
			for d := range results {
				if strings.Contains(string(in), d) {
					jobs[d], last = string(in), d
				}
			}
		case strings.HasPrefix(cmd, "get job"):
			if results[last] == "" {
				return []byte("/DeadlineExceeded"), nil
			}
			return []byte("1/"), nil
		case strings.HasPrefix(cmd, "logs"):
			return []byte(results[last]), nil
		}
		return nil, nil
	}
	if err := c.scanAll(context.Background()); err != nil {
		t.Fatal(err)
	}
	s, err := ReadScan(c.WorkDir)
	if err != nil || len(s.Images) != 2 || s.At.IsZero() {
		t.Fatalf("%v %+v", err, s)
	}
	g, a := s.In("garrison"), s.In("todo")
	if len(g) != 1 || g[0].Counts["High"] != 1 || g[0].Fixed != 1 || len(g[0].Urgent) != 1 || !g[0].Urgent[0].Exploited {
		t.Errorf("garrison: %+v", g)
	}
	if len(a) != 1 || len(a[0].Where) != 1 || a[0].Counts["Critical"] != 1 || len(a[0].Urgent) != 1 {
		t.Errorf("todo: %+v", a)
	}
	// Only the installation's own image comes with a token, for its one repo.
	if len(scopes) != 1 || scopes[0] != "repository:todo/app:pull" {
		t.Errorf("scopes: %q", scopes)
	}
	if strings.Contains(jobs[digestA], "short-lived") || !strings.Contains(jobs[digestB], "short-lived") {
		t.Error("the token goes with the wrong image")
	}
	for d, j := range jobs {
		if strings.Contains(j, "platform-key") || !strings.Contains(j, `"automountServiceAccountToken":false`) || !strings.Contains(j, `"runAsNonRoot":true`) {
			t.Errorf("%s: the scanner has more than it needs: %s", d, j)
		}
	}
	if len(seen.events) != 2 {
		t.Fatalf("told: %+v", seen.events)
	}
	for _, e := range seen.events {
		if e.Kind != events.KindVulnerability || e.Audience != events.AudienceMembers {
			t.Errorf("event: %+v", e)
		}
		if e.Unit == "garrison" && (!strings.Contains(e.Title, "grafana has 1 urgent known vulnerability, used by attackers already") || strings.Contains(e.Detail, "libfoo")) {
			t.Errorf("garrison's: %+v", e)
		}
	}

	// The next scan tells of nothing twice, also of an image that could not
	// be scanned in between.
	good := results[digestA]
	results[digestA] = ""
	if err := c.scanAll(context.Background()); err != nil {
		t.Fatal(err)
	}
	if s, _ = ReadScan(c.WorkDir); s.In("garrison")[0].Error == "" || len(s.In("garrison")[0].Urgent) != 1 {
		t.Errorf("not scanned: %+v", s.In("garrison"))
	}
	results[digestA] = good
	c.scanAll(context.Background())
	if len(seen.events) != 2 {
		t.Errorf("told twice: %+v", seen.events[2:])
	}
}

func TestScanIsDue(t *testing.T) {
	c, _ := setup(t)
	os.MkdirAll(c.WorkDir, 0o755)
	started := make(chan struct{}, 9)
	c.Run = func(context.Context, []string, []byte, string, ...string) ([]byte, error) {
		started <- struct{}{}
		return nil, errors.New("no cluster")
	}
	ctx, now := context.Background(), time.Now()
	due := func(at time.Time) bool {
		c.scanDue(ctx, at)
		select {
		case <-started:
			for { // until it has ended
				c.scan.mu.Lock()
				r := c.scan.running
				c.scan.mu.Unlock()
				if !r {
					return true
				}
				time.Sleep(time.Millisecond)
			}
		case <-time.After(50 * time.Millisecond):
			return false
		}
	}
	if due(now) {
		t.Error("without a scanner")
	}
	c.Scanner = "x"
	if due(now) || due(now.Add(time.Minute)) {
		t.Error("right after the first start")
	}
	if !due(now.Add(2 * time.Hour)) {
		t.Error("not after the first hour")
	}
	data, _ := json.Marshal(Scan{Since: now.Add(-48 * time.Hour), Tried: now})
	os.WriteFile(filepath.Join(c.WorkDir, ScanFile), data, 0o644)
	if due(now.Add(23*time.Hour)) || !due(now.Add(25*time.Hour)) {
		t.Error("not once a day")
	}
	c.ScanOff = true
	if due(now.Add(25 * time.Hour)) {
		t.Error("switched off")
	}
}

func TestParseScan(t *testing.T) {
	if _, err := parseScan(scanLine("CVE-1", "High", "fixed", "2", "a", "1", "0", "", "")); err == nil || !strings.Contains(err.Error(), "cut off") {
		t.Errorf("cut off: %v", err)
	}
	if _, err := parseScan(scanMark + "\tCVE-1\n"); err == nil {
		t.Error("a line of another shape passes")
	}
	if f, err := parseScan("\n" + scanMark + "-END\n"); err != nil || len(f) != 0 {
		t.Errorf("nothing found: %v %v", f, err)
	}
}

// What was compared with the wrong distribution's versions is neither
// counted nor urgent, however bad it looks, but its number is kept.
func TestScanUnsure(t *testing.T) {
	for _, c := range []struct {
		kind, list, distro string
		want               bool
	}{
		{"deb", "redhat:distro:redhat:9", "centos redhat fedora", true},
		{"rpm", "redhat:distro:redhat:9", "redhat fedora", false},
		{"binary", "nvd:cpe", "centos redhat fedora", true},
		{"binary", "nvd:cpe", " ", false},
		{"binary", "nvd:cpe", "alpine ", false},
		{"deb", "debian:distro:debian:12", "debian ", false},
		{"apk", "alpine:distro:alpine:3.22", "alpine ", false},
		{"go-module", "github:language:go", "centos redhat fedora", false},
	} {
		found, err := parseScan(scanLine("CVE-1", "Critical", "fixed", "2", "a", "1", "1", "0.9", "", c.kind, c.list, c.distro) + scanMark + "-END\n")
		if err != nil || len(found) != 1 {
			t.Fatalf("%+v: %v %v", c, found, err)
		}
		var i ImageScan
		i.count(found)
		if found[0].Unsure != c.want || (i.Unsure == 1) != c.want || (len(i.Urgent) == 0) != c.want || (i.Counts["Critical"] == 0) != c.want {
			t.Errorf("%+v: %+v", c, i)
		}
	}
}
