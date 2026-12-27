package installpage

import (
	"archive/zip"
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

var twoDisks = []Disk{{ID: "nvme-A", Size: "1.0 TB"}, {ID: "ata-B", Holds: []string{"zfs"}}}

func good() Answers {
	return Answers{Name: "catterick", Domain: "home.example", Email: "you@home.example", Timezone: "Europe/Berlin", SystemDisk: "nvme-A"}
}

func TestAnswers(t *testing.T) {
	if err := good().Check(twoDisks); err != nil {
		t.Fatal(err)
	}
	// The installer's shell reads them: nothing in them may be a command.
	for what, change := range map[string]func(*Answers){
		"a name with a command":     func(a *Answers) { a.Name = "a$(reboot)" },
		"a domain with a new line":  func(a *Answers) { a.Domain = "home.example\nX=1" },
		"an email with a command":   func(a *Answers) { a.Email = "a;reboot@home.example" },
		"a time zone with a space":  func(a *Answers) { a.Timezone = "UTC reboot" },
		"a disk that is not there":  func(a *Answers) { a.SystemDisk = "nvme-C" },
		"no disk":                   func(a *Answers) { a.SystemDisk = "" },
		"one disk for both":         func(a *Answers) { a.PoolDisk = "nvme-A" },
		"a full disk, not said":     func(a *Answers) { a.PoolDisk = "ata-B" },
		"a full disk, half said so": func(a *Answers) { a.PoolDisk, a.Erase = "ata-B", "yes" },
	} {
		a := good()
		change(&a)
		if a.Check(twoDisks) == nil {
			t.Errorf("%s was taken", what)
		}
	}
	a := good()
	a.PoolDisk, a.Erase = "ata-B", "erase"
	if err := a.Check(twoDisks); err != nil {
		t.Error(err)
	}
	if got := a.File("SCAN_IMAGES=off"); got != "SCAN_IMAGES=off\nDOMAIN=home.example\nADMIN_EMAIL=you@home.example\nTIMEZONE=Europe/Berlin\n" {
		t.Errorf("the answers' file: %q", got)
	}
}

func TestReadDisks(t *testing.T) {
	disks := `{"metadata":{"id":"nvme0n1"},"spec":{"size":2000398934016,"model":"Samsung SSD 990 PRO","transport":"nvme","symlinks":["/dev/disk/by-id/nvme-eui.0025","/dev/disk/by-id/nvme-Samsung_SSD_990_PRO_S6Z","/dev/disk/by-path/x"]}}
{"metadata":{"id":"sda"},"spec":{"size":4000787030016,"model":"WDC","rotational":true,"symlinks":["/dev/disk/by-id/wwn-0x5"]}}
{"metadata":{"id":"sr0"},"spec":{"size":9000000000,"cdrom":true,"symlinks":["/dev/disk/by-id/cd"]}}
{"metadata":{"id":"sdb"},"spec":{"size":4000000000,"symlinks":["/dev/disk/by-id/usb-stick"]}}`
	volumes := `{"metadata":{"id":"sda"},"spec":{"name":"gpt"}}
{"metadata":{"id":"sda1"},"spec":{"parent":"/dev/sda","name":"ext4","label":"photos"}}
{"metadata":{"id":"nvme0n1"},"spec":{}}`
	got, err := ReadDisks(strings.NewReader(disks), strings.NewReader(volumes))
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("a CD and a small stick are no disks to install on: %+v", got)
	}
	if got[0].ID != "nvme-Samsung_SSD_990_PRO_S6Z" || got[0].Kind != "nvme" || got[0].Size != "2.0 TB" || len(got[0].Holds) != 0 {
		t.Errorf("the empty one: %+v", got[0])
	}
	if got[1].ID != "wwn-0x5" || got[1].Kind != "hdd" || strings.Join(got[1].Holds, ", ") != "gpt, ext4 (photos)" {
		t.Errorf("the full one: %+v", got[1])
	}
}

// browser is one on the page: it keeps cookies and follows nothing.
type browser struct {
	t      *testing.T
	h      http.Handler
	cookie *http.Cookie
}

func (b *browser) do(method, path string, form url.Values) *httptest.ResponseRecorder {
	b.t.Helper()
	r := httptest.NewRequest(method, "https://10.0.0.5:8443"+path, strings.NewReader(form.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if method == http.MethodPost {
		r.Header.Set("Origin", "https://10.0.0.5:8443")
	}
	if b.cookie != nil {
		r.AddCookie(b.cookie)
	}
	w := httptest.NewRecorder()
	b.h.ServeHTTP(w, r)
	for _, c := range w.Result().Cookies() {
		b.cookie = c
	}
	return w
}

func (b *browser) until(what string) string {
	b.t.Helper()
	for range 200 {
		if s := b.do("GET", "/state", nil).Body.String(); strings.Contains(s, what) {
			return s
		}
		time.Sleep(10 * time.Millisecond)
	}
	b.t.Fatalf("never %s", what)
	return ""
}

func TestThePageAsksForTheCodeAndInstalls(t *testing.T) {
	state, err := NewState("")
	if err != nil {
		t.Fatal(err)
	}
	if len(plain(state.Code)) != 8 || len(state.Fingerprint()) != 95 {
		t.Fatalf("code %q, fingerprint %q", state.Code, state.Fingerprint())
	}
	var asked []Answers
	s := &Server{State: state, Disks: func(context.Context) ([]Disk, error) { return twoDisks, nil },
		Install: func(_ context.Context, a Answers, _ string, out io.Writer) error {
			asked = append(asked, a)
			_, _ = io.WriteString(out, "==> Talos installs itself\n")
			if len(asked) == 1 {
				return io.ErrUnexpectedEOF
			}
			return nil
		}}
	b := &browser{t: t, h: s.Handler()}
	form := url.Values{"name": {"catterick"}, "domain": {"Home.Example"}, "email": {"you@home.example"}, "timezone": {"UTC"}, "system": {"nvme-A"}}

	if w := b.do("GET", "/", nil); strings.Contains(w.Body.String(), "nvme-A") {
		t.Error("the disks are shown without the code")
	}
	for _, p := range []string{"/state", "/keys.zip"} {
		if w := b.do("GET", p, nil); w.Code != http.StatusForbidden {
			t.Errorf("%s without the code: %d", p, w.Code)
		}
	}
	if w := b.do("POST", "/install", form); w.Code != http.StatusForbidden || len(asked) != 0 {
		t.Errorf("installing without the code: %d", w.Code)
	}
	if w := b.do("POST", "/code", url.Values{"code": {"AAAA-AAAA"}}); w.Code != http.StatusForbidden || b.cookie != nil {
		t.Errorf("a wrong code: %d", w.Code)
	}
	if w := b.do("POST", "/code", url.Values{"code": {" " + strings.ToLower(state.Code)}}); w.Code != http.StatusSeeOther {
		t.Fatalf("the code: %d", w.Code)
	}
	if w := b.do("GET", "/", nil); !strings.Contains(w.Body.String(), "nvme-A") {
		t.Error("the disks are not shown with the code")
	}
	// A form another site's page sends in this browser.
	r := httptest.NewRequest("POST", "https://10.0.0.5:8443/install", strings.NewReader(form.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.Header.Set("Origin", "https://elsewhere.example")
	r.AddCookie(b.cookie)
	w := httptest.NewRecorder()
	b.h.ServeHTTP(w, r)
	if w.Code != http.StatusForbidden || len(asked) != 0 {
		t.Errorf("another site's form: %d", w.Code)
	}

	bad := url.Values{"name": {"catterick"}, "domain": {"home"}}
	if w := b.do("POST", "/install", bad); w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "the domain") || !strings.Contains(w.Body.String(), `value="catterick"`) {
		t.Errorf("bad answers come back with what is wrong: %d", w.Code)
	}
	b.do("POST", "/install", form)
	b.until(`"phase":"failed"`)
	b.do("POST", "/again", nil)
	if w := b.do("GET", "/", nil); !strings.Contains(w.Body.String(), `value="home.example"`) {
		t.Error("after a failure the answers are gone")
	}
	b.do("POST", "/install", form)
	if got := b.until(`"phase":"restarting"`); !strings.Contains(got, "Talos installs itself") {
		t.Errorf("the installer's output is not shown: %s", got)
	}
}

func TestTheKeysAreKeptBeforeThePageGoes(t *testing.T) {
	state, err := NewState("TEST-CODE")
	if err != nil {
		t.Fatal(err)
	}
	finished := make(chan bool, 1)
	s := &Server{State: state, Installed: true, Name: "catterick", Domain: "home.example",
		Install: func(_ context.Context, _ Answers, _ string, out io.Writer) error {
			_, _ = io.WriteString(out, "    AGE-SECRET-KEY-1QQQQ\n")
			return nil
		},
		Keys: func(context.Context) (map[string][]byte, error) {
			return map[string][]byte{"talosconfig": []byte("x")}, nil
		},
		Link:   func() string { return "https://garrison.home.example/setup?token=abc" },
		Finish: func(context.Context) error { finished <- true; return nil }}
	b := &browser{t: t, h: s.Handler()}
	b.do("POST", "/code", url.Values{"code": {"TEST-CODE"}})
	if w := b.do("GET", "/keys.zip", nil); w.Code != http.StatusConflict {
		t.Errorf("keys before there are any: %d", w.Code)
	}
	s.Work(context.Background(), Answers{}, "")
	if got := b.until(`"phase":"keys"`); strings.Contains(got, "AGE-SECRET-KEY") {
		t.Error("the page's log shows the recovery key")
	}
	if w := b.do("POST", "/finish", url.Values{"kept": {"yes"}}); w.Code != http.StatusSeeOther || !strings.Contains(b.do("GET", "/", nil).Body.String(), "Download the keys and say") {
		t.Error("it ends without the keys downloaded")
	}
	z := b.do("GET", "/keys.zip", nil).Body.Bytes()
	r, err := zip.NewReader(bytes.NewReader(z), int64(len(z)))
	if err != nil || len(r.File) != 1 || r.File[0].Name != "garrison-catterick/talosconfig" || r.File[0].Mode().Perm() != 0o600 {
		t.Fatalf("the keys' file: %v", err)
	}
	if w := b.do("POST", "/finish", url.Values{"kept": {"yes"}}); !strings.Contains(w.Body.String(), "setup?token=abc") {
		t.Errorf("the link to go on: %d", w.Code)
	}
	select {
	case <-finished:
	case <-time.After(5 * time.Second):
		t.Error("the setup's files stay on the machine")
	}
}

func TestRegistry(t *testing.T) {
	dir := t.TempDir()
	hash := strings.Repeat("a", 64)
	if err := os.MkdirAll(filepath.Join(dir, "blobs", "sha256"), 0o700); err != nil {
		t.Fatal(err)
	}
	for name, content := range map[string]string{"blobs/sha256/" + hash: "manifest", "secret": "no",
		"index.json": `{"manifests":[{"mediaType":"application/vnd.oci.image.manifest.v1+json","digest":"sha256:` + hash + `"}]}`} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	h := Registry(dir)
	for path, want := range map[string]int{"/v2/": 200, "/v2/garrison/installer/manifests/v1.15.0": 200, "/v2/garrison/installer/blobs/sha256:" + hash: 200,
		"/v2/garrison/installer/manifests/sha256:" + strings.Repeat("b", 64): 404, "/v2/garrison/installer/blobs/sha256:..%2F..%2Fsecret": 404, "/": 404} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", path, nil))
		if w.Code != want {
			t.Errorf("%s: %d, want %d", path, w.Code, want)
		}
	}
}
