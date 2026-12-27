package installpage

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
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
	if got := a.File("SCAN_IMAGES=off"); got != "SCAN_IMAGES=off\nDOMAIN=home.example\nADMIN_EMAIL=you@home.example\nTIMEZONE=Europe/Berlin\nMACHINE_NAME=catterick\nTLS_MODE=selfsigned\n" {
		t.Errorf("the answers' file: %q", got)
	}
}

func TestCertificate(t *testing.T) {
	c := Certificate{LetsEncrypt: true, DNSProvider: "namecheap", DNSCredentials: "# mine\r\nexport NAMECHEAP_API_USER=\"me\"\r\n\n NAMECHEAP_API_KEY = a=b$(c) \n"}
	if err := c.Check(); err != nil {
		t.Fatal(err)
	}
	if got, _ := c.Credentials(); got != "NAMECHEAP_API_USER=me\nNAMECHEAP_API_KEY=a=b$(c)\n" {
		t.Errorf("the credentials' file: %q", got)
	}
	a := good()
	a.Certificate = c
	file := a.File("TLS_MODE=selfsigned\n")
	if !strings.HasSuffix(file, "TLS_MODE=letsencrypt\nACME_DNS_PROVIDER=namecheap\nACME_DNS_ENV=acme-dns.env\n") {
		t.Errorf("the answers' file: %q", file)
	}
	if strings.Contains(file, "a=b") {
		t.Error("the credentials are in the answers, which a shell reads")
	}
	if got := ReadCertificate(file); !got.LetsEncrypt || got.DNSProvider != "namecheap" {
		t.Errorf("read back: %+v", got)
	}
	if got := ReadCertificate((Certificate{}).Change(file)); got != (Certificate{}) {
		t.Errorf("changed to Garrison's own: %+v", got)
	}
	for what, bad := range map[string]Certificate{
		"no provider":               {LetsEncrypt: true, DNSCredentials: "A=b"},
		"a provider with a command": {LetsEncrypt: true, DNSProvider: "a;reboot", DNSCredentials: "A=b"},
		"no credentials":            {LetsEncrypt: true, DNSProvider: "namecheap", DNSCredentials: "\n# none\n"},
		"a line that is none":       {LetsEncrypt: true, DNSProvider: "namecheap", DNSCredentials: "A=b\nhunter2"},
		"a key without a value":     {LetsEncrypt: true, DNSProvider: "namecheap", DNSCredentials: "A="},
	} {
		if err := bad.Check(); err == nil {
			t.Errorf("%s was taken", what)
		} else if strings.Contains(err.Error(), "hunter2") {
			t.Errorf("%s: the error repeats what was typed", what)
		}
	}
}

func TestACertificateThatDoesNotComeIsCorrected(t *testing.T) {
	state, err := NewState("TEST-CODE")
	if err != nil {
		t.Fatal(err)
	}
	first := Certificate{LetsEncrypt: true, DNSProvider: "namecheap", DNSCredentials: "NAMECHEAP_API_KEY=wrong\n"}
	var tried []Certificate
	s := &Server{State: state, Installed: true, Name: "catterick", Certificate: first,
		Install: func(_ context.Context, a Answers, _ string, _ io.Writer) error {
			tried = append(tried, a.Certificate)
			return io.ErrUnexpectedEOF
		}}
	b := &browser{t: t, h: s.Handler()}
	b.do("POST", "/code", url.Values{"code": {"TEST-CODE"}})
	s.Work(context.Background(), Answers{Certificate: first}, "")
	page := b.do("GET", "/", nil).Body.String()
	if !strings.Contains(page, `value="namecheap"`) || strings.Contains(page, "wrong") {
		t.Error("the page is to show the provider, and not the credentials")
	}
	again := func(form url.Values) {
		t.Helper()
		n := len(tried)
		b.do("POST", "/again", form)
		for range 200 {
			s.mu.Lock()
			done := s.phase == "failed"
			s.mu.Unlock()
			if done && len(tried) > n {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatal("it was not tried again")
	}
	again(url.Values{"certificate": {"letsencrypt"}, "provider": {"namecheap"}, "credentials": {""}})
	again(url.Values{"certificate": {"letsencrypt"}, "provider": {"namecheap"}, "credentials": {"NAMECHEAP_API_KEY=right"}})
	b.do("POST", "/again", url.Values{"certificate": {"letsencrypt"}, "provider": {"cloudflare"}, "credentials": {""}})
	if len(tried) != 3 || !strings.Contains(b.do("GET", "/state", nil).Body.String(), "credentials") {
		t.Error("another provider without its credentials was tried")
	}
	again(url.Values{"certificate": {"own"}})
	if tried[1].DNSCredentials != first.DNSCredentials || tried[2].DNSCredentials != "NAMECHEAP_API_KEY=right" || tried[3].LetsEncrypt {
		t.Errorf("tried: %+v", tried)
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

// machineWith is a machine whose disk sda holds partitions, with these labels.
func machineWith(t *testing.T, labels ...string) Machine {
	t.Helper()
	m := Machine{Block: t.TempDir(), Dev: t.TempDir()}
	put := func(content string, path ...string) {
		p := filepath.Join(append([]string{m.Block, "sda"}, path...)...)
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	const each = 8192 // sectors: 4 MB
	put(strconv.Itoa((len(labels)+1)*each)+"\n", "size")
	for i, l := range labels {
		n := "sda" + strconv.Itoa(i+1)
		put(strconv.Itoa(i+1)+"\n", n, "partition")
		put("DEVNAME="+n+"\nPARTNAME="+l+"\n", n, "uevent")
		put(strconv.Itoa(2048+i*each)+"\n", n, "start")
		put(strconv.Itoa(each)+"\n", n, "size")
	}
	full := bytes.Repeat([]byte{7}, (len(labels)+1)*each*512)
	if err := os.WriteFile(filepath.Join(m.Dev, "sda"), full, 0o600); err != nil {
		t.Fatal(err)
	}
	return m
}

func TestASystemOfBefore(t *testing.T) {
	if got := machineWith(t, "photos").Systems(); len(got) != 0 {
		t.Errorf("a disk of photos is taken for a system: %+v", got)
	}
	m := machineWith(t, "EFI", "META", "STATE", "r-pool")
	if got := m.Systems(); len(got) != 1 || got[0].Dev != "sda" {
		t.Fatalf("the old system is not seen: %+v", got)
	}
	if err := m.Wipe("sda"); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(m.Dev, "sda"))
	if err != nil {
		t.Fatal(err)
	}
	const mb, part, first = 1 << 20, 4 << 20, 1 << 20
	if len(b) != 5*part {
		t.Fatalf("the disk's size changed: %d", len(b))
	}
	for i := range 4 {
		for _, at := range []int{first + i*part, first + (i+1)*part - mb} {
			if !bytes.Equal(b[at:at+mb], make([]byte, mb)) {
				t.Errorf("partition %d still says what it holds, at %d", i+1, at)
			}
		}
	}
	if !bytes.Equal(b[:mb], make([]byte, mb)) || !bytes.Equal(b[len(b)-mb:], make([]byte, mb)) {
		t.Error("the partition table is still there")
	}
}

func TestTheOldSystemGoesFirst(t *testing.T) {
	state, err := NewState("TEST-CODE")
	if err != nil {
		t.Fatal(err)
	}
	cleared := make(chan bool, 1)
	s := &Server{State: state, Systems: []Disk{{Dev: "sda", Size: "1.0 TB"}},
		Disks: func(context.Context) ([]Disk, error) { t.Error("Talos was asked for its disks"); return nil, nil },
		Clear: func() error { cleared <- true; return nil }}
	b := &browser{t: t, h: s.Handler()}
	b.do("POST", "/code", url.Values{"code": {"TEST-CODE"}})
	if w := b.do("GET", "/", nil); !strings.Contains(w.Body.String(), "has a system already") {
		t.Error("the page does not say so")
	}
	if w := b.do("POST", "/clear", url.Values{"erase": {"yes"}}); w.Code != http.StatusBadRequest {
		t.Errorf("without the word: %d", w.Code)
	}
	if w := b.do("POST", "/install", url.Values{}); w.Code != http.StatusConflict {
		t.Errorf("installing beside it: %d", w.Code)
	}
	select {
	case <-cleared:
		t.Fatal("erased without the word")
	default:
	}
	b.do("POST", "/clear", url.Values{"erase": {"erase"}})
	select {
	case <-cleared:
	case <-time.After(5 * time.Second):
		t.Error("nothing is erased")
	}
}

func TestThePageWaitsForTheDisks(t *testing.T) {
	state, err := NewState("TEST-CODE")
	if err != nil {
		t.Fatal(err)
	}
	asked := 0
	s := &Server{State: state, Disks: func(context.Context) ([]Disk, error) {
		switch asked++; asked {
		case 1:
			return nil, io.ErrUnexpectedEOF // Talos does not answer yet
		case 2:
			return nil, nil
		}
		return twoDisks, nil
	}}
	b := &browser{t: t, h: s.Handler()}
	b.do("POST", "/code", url.Values{"code": {"TEST-CODE"}})
	if w := b.do("GET", "/", nil); !strings.Contains(w.Body.String(), "nvme-A") || strings.Contains(w.Body.String(), "cannot be read") {
		t.Error("the page did not wait for the disks")
	}
	s.Disks, s.Wait = func(context.Context) ([]Disk, error) { return nil, nil }, time.Millisecond
	if w := b.do("GET", "/", nil); !strings.Contains(w.Body.String(), "Look again") {
		t.Error("a machine without disks is not told so")
	}
}

func keysZip(t *testing.T, names ...string) string {
	t.Helper()
	var b bytes.Buffer
	z := zip.NewWriter(&b)
	for _, n := range names {
		f, err := z.Create("garrison-catterick/" + n)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = io.WriteString(f, "content of "+n)
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	return b.String()
}

func TestAMachineJoins(t *testing.T) {
	state, err := NewState("TEST-CODE")
	if err != nil {
		t.Fatal(err)
	}
	var got []Answers
	s := &Server{State: state, Disks: func(context.Context) ([]Disk, error) { return twoDisks, nil },
		Install: func(_ context.Context, a Answers, _ string, _ io.Writer) error {
			got = append(got, a)
			if len(got) == 1 {
				return errors.New("a machine is called aldershot already")
			}
			return nil
		}}
	b := &browser{t: t, h: s.Handler()}
	b.do("POST", "/code", url.Values{"code": {"TEST-CODE"}})
	// send posts the form as the page does, with the file if there is one.
	send := func(name, file string) *httptest.ResponseRecorder {
		var body bytes.Buffer
		m := multipart.NewWriter(&body)
		for k, v := range map[string]string{"what": "join", "name": name, "system": "nvme-A", "pool": "", "certificate": "own"} {
			_ = m.WriteField(k, v)
		}
		if file != "" {
			f, _ := m.CreateFormFile("keys", "garrison-catterick.zip")
			_, _ = io.WriteString(f, file)
		}
		_ = m.Close()
		r := httptest.NewRequest("POST", "https://10.0.0.5:8443/install", &body)
		r.Header.Set("Content-Type", m.FormDataContentType())
		r.Header.Set("Origin", "https://10.0.0.5:8443")
		r.AddCookie(b.cookie)
		w := httptest.NewRecorder()
		b.h.ServeHTTP(w, r)
		return w
	}
	for file, why := range map[string]string{"": "choose the zip", "no zip": "not the zip", keysZip(t, "talosconfig"): "no machine.yaml"} {
		if w := send("aldershot", file); w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), why) {
			t.Errorf("%d, not told: %s", w.Code, why)
		}
	}
	if w := send("aldershot", keysZip(t, "talosconfig", "ca/ca.key", "machine.yaml")); w.Code != http.StatusSeeOther {
		t.Fatalf("refused: %d %s", w.Code, w.Body)
	}
	b.until(`"phase":"failed"`)
	b.do("POST", "/again", nil)
	if p := b.do("GET", "/", nil).Body.String(); !strings.Contains(p, "chose before is still here") || strings.Contains(p, "content of") {
		t.Error("after a failure the page is to say that it has the keys, and not show them")
	}
	if w := send("tidworth", ""); w.Code != http.StatusSeeOther {
		t.Fatalf("again, without the file: %d %s", w.Code, w.Body)
	}
	b.until(`"phase":"restarting"`)
	last := got[len(got)-1]
	if !last.Join || last.Name != "tidworth" || len(last.Keys) != 2 || string(last.Keys["machine.yaml"]) != "content of machine.yaml" {
		t.Errorf("joins with: %+v", last)
	}
	if !strings.Contains(b.do("GET", "/", nil).Body.String(), "joins = true") {
		t.Error("the page waits for a machine that does not come back to it")
	}
}
