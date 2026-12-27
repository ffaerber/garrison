package installpage

import (
	"archive/zip"
	"bufio"
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"html/template"
	"io"
	"log"
	"math/big"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

//go:embed page.html
var pageHTML string

var page = template.Must(template.New("page").Parse(pageHTML))

// State is what the page keeps over the machine's restart: in Talos's
// configuration, with the installer's files, until the setup is done.
type State struct {
	Code string // what the machine's screen shows
	Cert string // PEM, the page's own, so that the browser asks once
	Key  string
}

// NewState makes the code and the page's certificate.
func NewState(code string) (State, error) {
	if code == "" {
		// No letters or digits that look alike; 8 of 30 are 39 bits.
		const letters = "ABCDEFGHJKMNPQRSTVWXYZ23456789"
		for i := range 8 {
			n, err := rand.Int(rand.Reader, big.NewInt(int64(len(letters))))
			if err != nil {
				return State{}, err
			}
			if i == 4 {
				code += "-"
			}
			code += string(letters[n.Int64()])
		}
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return State{}, err
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 100))
	if err != nil {
		return State{}, err
	}
	// The machine's clock may be off before it is set.
	cert := &x509.Certificate{SerialNumber: serial, Subject: pkix.Name{CommonName: "Garrison's setup"}, DNSNames: []string{"garrison-setup"},
		NotBefore: time.Now().AddDate(-1, 0, 0), NotAfter: time.Now().AddDate(1, 0, 0),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	der, err := x509.CreateCertificate(rand.Reader, cert, cert, &key.PublicKey, key)
	if err != nil {
		return State{}, err
	}
	k, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return State{}, err
	}
	return State{Code: code,
		Cert: string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})),
		Key:  string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: k}))}, nil
}

// Fingerprint is the certificate's, as browsers show it.
func (s State) Fingerprint() string {
	b, _ := pem.Decode([]byte(s.Cert))
	if b == nil {
		return ""
	}
	sum := sha256.Sum256(b.Bytes)
	h := strings.ToUpper(hex.EncodeToString(sum[:]))
	var parts []string
	for i := 0; i < len(h); i += 2 {
		parts = append(parts, h[i:i+2])
	}
	return strings.Join(parts, ":")
}

// Server is the page.
type Server struct {
	State     State
	Installed bool   // it runs from the machine's disk: only the platform is left
	Name      string // the machine's, once installed
	Domain    string // once installed
	Defaults  string // answers the image brings
	// Certificate is the one chosen, once installed: another may be given
	// after a failure.
	Certificate Certificate
	// Systems are the disks with a Talos of before, which must go first;
	// Clear wipes them and restarts the machine.
	Systems []Disk
	Clear   func() error
	// Disks lists the machine's.
	Disks func(ctx context.Context) ([]Disk, error)
	Wait  time.Duration // for a first disk; 20 seconds by default
	// Install runs the installer's part of now, its output to out. address is
	// the machine's, as the browser reached it.
	Install func(ctx context.Context, a Answers, address string, out io.Writer) error
	// Keys are the files to keep, by name.
	Keys func(ctx context.Context) (map[string][]byte, error)
	// Link is where the setup goes on, in Garrison itself.
	Link func() string
	// Finish removes what the setup kept on the machine, and the page.
	Finish func(ctx context.Context) error

	mu       sync.Mutex
	answers  Answers
	phase    string // "" (asks), working, restarting, failed, keys
	problem  string
	lines    []string
	saved    bool
	joining  map[string][]byte // the keys to join with, once given
	guessing sync.Mutex
}

const cookie = "garrison-setup"

func (s *Server) session() string {
	m := hmac.New(sha256.New, []byte(s.State.Key))
	m.Write([]byte(s.State.Code))
	return hex.EncodeToString(m.Sum(nil))
}

func plain(code string) string {
	return strings.ToUpper(strings.NewReplacer("-", "", " ", "").Replace(code))
}

// Handler serves the page; everything but the code's form asks for the code.
func (s *Server) Handler() http.Handler {
	in := http.NewServeMux()
	in.HandleFunc("GET /{$}", s.show)
	in.HandleFunc("GET /state", s.state)
	in.HandleFunc("POST /install", s.install)
	in.HandleFunc("POST /clear", s.clear)
	in.HandleFunc("POST /again", s.again)
	in.HandleFunc("GET /keys.zip", s.keys)
	in.HandleFunc("POST /finish", s.finish)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; script-src 'unsafe-inline'; connect-src 'self'; form-action 'self'; frame-ancestors 'none'; base-uri 'none'")
		w.Header().Set("Referrer-Policy", "same-origin")
		if r.Method == http.MethodPost {
			// Another site's page cannot send its forms here.
			if o := r.Header.Get("Origin"); o != "https://"+r.Host {
				http.Error(w, "from another page", http.StatusForbidden)
				return
			}
			// The most is a main machine's keys, a few dozen KB.
			r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
		}
		if r.Method == http.MethodPost && r.URL.Path == "/code" {
			s.code(w, r)
			return
		}
		if c, err := r.Cookie(cookie); err != nil || subtle.ConstantTimeCompare([]byte(c.Value), []byte(s.session())) != 1 {
			if r.URL.Path != "/" {
				http.Error(w, "the code first", http.StatusForbidden)
				return
			}
			s.render(w, http.StatusOK, map[string]any{"View": "code"})
			return
		}
		in.ServeHTTP(w, r)
	})
}

func (s *Server) render(w http.ResponseWriter, status int, data map[string]any) {
	var b bytes.Buffer
	if err := page.Execute(&b, data); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	_, _ = w.Write(b.Bytes())
}

// code takes the code the machine's screen shows: one try a second, for all.
func (s *Server) code(w http.ResponseWriter, r *http.Request) {
	s.guessing.Lock()
	ok := subtle.ConstantTimeCompare([]byte(plain(r.FormValue("code"))), []byte(plain(s.State.Code))) == 1
	if !ok {
		time.Sleep(time.Second)
	}
	s.guessing.Unlock()
	if !ok {
		s.render(w, http.StatusForbidden, map[string]any{"View": "code", "Problem": "That is not the code on the machine's screen."})
		return
	}
	http.SetCookie(w, &http.Cookie{Name: cookie, Value: s.session(), Path: "/", Secure: true, HttpOnly: true, SameSite: http.SameSiteStrictMode})
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func (s *Server) show(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	phase, answers, problem, saved := s.phase, s.answers, s.problem, s.saved
	s.mu.Unlock()
	switch phase {
	case "":
		if s.Installed {
			// Its installer is about to begin.
			s.render(w, http.StatusOK, map[string]any{"View": "work", "Installed": true, "Name": s.Name, "Certificate": s.certificate()})
			return
		}
		if len(s.Systems) > 0 {
			s.render(w, http.StatusOK, map[string]any{"View": "old", "Disks": s.Systems})
			return
		}
		s.ask(w, r, http.StatusOK, answers, "")
	case "keys":
		s.render(w, http.StatusOK, map[string]any{"View": "keys", "Name": s.Name, "Domain": s.Domain, "Address": local(r), "Problem": problem, "Saved": saved, "LetsEncrypt": s.certificate().LetsEncrypt})
	default:
		s.render(w, http.StatusOK, map[string]any{"View": "work", "Installed": s.Installed, "Name": s.Name, "Certificate": s.certificate(), "Joins": answers.Join, "NewName": answers.Name})
	}
}

// certificate is the one chosen, for the page: without the credentials.
func (s *Server) certificate() Certificate {
	s.mu.Lock()
	defer s.mu.Unlock()
	c := s.Certificate
	c.DNSCredentials = ""
	return c
}

// certificateOf is what the form says of it.
func certificateOf(r *http.Request) Certificate {
	return Certificate{LetsEncrypt: r.FormValue("certificate") == "letsencrypt",
		DNSProvider: strings.ToLower(strings.TrimSpace(r.FormValue("provider"))), DNSCredentials: r.FormValue("credentials")}
}

func (s *Server) ask(w http.ResponseWriter, r *http.Request, status int, a Answers, problem string) {
	// The page is there before Talos knows its disks.
	disks, err := s.Disks(r.Context())
	for end := time.Now().Add(s.wait()); (err != nil || len(disks) == 0) && time.Now().Before(end) && r.Context().Err() == nil; {
		time.Sleep(200 * time.Millisecond)
		disks, err = s.Disks(r.Context())
	}
	if err != nil {
		problem = strings.TrimSpace(problem + "\nThe disks cannot be read yet: " + err.Error())
	}
	s.mu.Lock()
	hasKeys := len(s.joining) > 0
	s.mu.Unlock()
	s.render(w, status, map[string]any{"View": "ask", "Disks": disks, "Answers": a, "Problem": problem, "HasKeys": hasKeys})
}

// wait is how long the page waits for a first disk.
func (s *Server) wait() time.Duration {
	if s.Wait > 0 {
		return s.Wait
	}
	return 20 * time.Second
}

// local is the address of this machine the browser reached.
func local(r *http.Request) string {
	a, _ := r.Context().Value(http.LocalAddrContextKey).(net.Addr)
	if a == nil {
		return ""
	}
	host, _, _ := net.SplitHostPort(a.String())
	return host
}

// clear wipes the disks of the system of before, once the person typed so.
// The machine restarts without waiting for this answer to arrive.
func (s *Server) clear(w http.ResponseWriter, r *http.Request) {
	if s.Installed || len(s.Systems) == 0 {
		http.Error(w, "there is no system of before", http.StatusConflict)
		return
	}
	if strings.TrimSpace(r.FormValue("erase")) == "erase" {
		s.render(w, http.StatusOK, map[string]any{"View": "cleared"})
		if f, is := w.(http.Flusher); is {
			f.Flush()
		}
		go func() {
			time.Sleep(time.Second)
			if err := s.Clear(); err != nil {
				log.Print("erasing the system of before: ", err)
			}
		}()
		return
	}
	s.render(w, http.StatusBadRequest, map[string]any{"View": "old", "Disks": s.Systems, "Problem": "Type erase to lose what these disks hold."})
}

func (s *Server) install(w http.ResponseWriter, r *http.Request) {
	if s.Installed || len(s.Systems) > 0 {
		http.Error(w, "installed already", http.StatusConflict)
		return
	}
	v := func(k string) string { return strings.TrimSpace(r.FormValue(k)) }
	a := Answers{Name: v("name"), Domain: strings.ToLower(v("domain")), Email: v("email"), Timezone: v("timezone"),
		SystemDisk: v("system"), PoolDisk: v("pool"), Erase: v("erase"), Certificate: certificateOf(r)}
	disks, err := s.Disks(r.Context())
	if a.Join = v("what") == "join"; a.Join && err == nil {
		a.Certificate = Certificate{}
		a.Keys, err = s.joinKeys(r)
	}
	if err == nil {
		err = a.Check(disks)
	}
	if err != nil {
		s.ask(w, r, http.StatusBadRequest, a, err.Error())
		return
	}
	s.mu.Lock()
	busy := s.phase == "working" || s.phase == "restarting"
	if !busy {
		s.answers, s.phase, s.problem, s.lines = a, "working", "", nil
	}
	s.mu.Unlock()
	if !busy {
		go s.Work(context.Background(), a, local(r))
	}
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

// joinKeys are the main machine's keys the form brings, or those it brought
// before a failure: a browser does not choose a file again by itself.
func (s *Server) joinKeys(r *http.Request) (map[string][]byte, error) {
	f, _, err := r.FormFile("keys")
	if err != nil {
		s.mu.Lock()
		defer s.mu.Unlock()
		return s.joining, nil
	}
	defer f.Close()
	b, err := io.ReadAll(f)
	if err != nil {
		return nil, err
	}
	keys, err := JoinKeys(b)
	if err == nil {
		s.mu.Lock()
		s.joining = keys
		s.mu.Unlock()
	}
	return keys, err
}

// again begins anew after a failure: with the questions, or, installed, with
// the platform's installer, which goes on where it was. The certificate may be
// another one then: wrong credentials show only there.
func (s *Server) again(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	failed := s.phase == "failed"
	if failed && s.Installed && r.FormValue("certificate") != "" {
		c := certificateOf(r)
		if c.LetsEncrypt && strings.TrimSpace(c.DNSCredentials) == "" && c.DNSProvider == s.Certificate.DNSProvider {
			c.DNSCredentials = s.Certificate.DNSCredentials // as they were
		}
		if err := c.Check(); err != nil {
			s.problem = err.Error()
			s.mu.Unlock()
			http.Redirect(w, r, "/", http.StatusSeeOther)
			return
		}
		s.Certificate = c
	}
	a := Answers{Certificate: s.Certificate}
	if failed {
		s.phase, s.problem, s.lines = "", "", nil
		if s.Installed {
			s.phase = "working"
		}
	}
	s.mu.Unlock()
	if failed && s.Installed {
		go s.Work(context.Background(), a, "")
	}
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

// Work runs the installer's part, for the page to show.
func (s *Server) Work(ctx context.Context, a Answers, address string) {
	s.mu.Lock()
	s.phase = "working"
	s.mu.Unlock()
	pr, pw := io.Pipe()
	read := make(chan struct{})
	go func() {
		defer close(read)
		sc := bufio.NewScanner(pr)
		sc.Buffer(nil, 1<<20)
		for sc.Scan() {
			s.say(sc.Text())
		}
		_, _ = io.Copy(io.Discard, pr)
	}()
	err := s.Install(ctx, a, address, pw)
	_ = pw.Close()
	<-read
	s.mu.Lock()
	defer s.mu.Unlock()
	switch {
	case err != nil:
		s.phase, s.problem = "failed", err.Error()
	case s.Installed:
		s.phase = "keys"
	default:
		s.phase = "restarting"
	}
}

// secretKey is a recovery key, which only the download holds.
var secretKey = regexp.MustCompile(`AGE-SECRET-KEY-[A-Z0-9]+`)

func (s *Server) say(line string) {
	line = secretKey.ReplaceAllString(line, "(in the download)")
	log.Print(line)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.lines = append(s.lines, line)
	if len(s.lines) > 2000 {
		s.lines = s.lines[len(s.lines)-2000:]
	}
}

func (s *Server) state(w http.ResponseWriter, _ *http.Request) {
	s.mu.Lock()
	out := map[string]any{"phase": s.phase, "problem": s.problem, "lines": append([]string{}, s.lines...), "installed": s.Installed}
	s.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(out)
}

func (s *Server) ready() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.phase == "keys"
}

// keys gives the files to keep, as a zip.
func (s *Server) keys(w http.ResponseWriter, r *http.Request) {
	if !s.ready() {
		http.Error(w, "not yet", http.StatusConflict)
		return
	}
	files, err := s.Keys(r.Context())
	if err != nil {
		http.Error(w, "the keys: "+err.Error(), http.StatusInternalServerError)
		return
	}
	var b bytes.Buffer
	z := zip.NewWriter(&b)
	dir := "garrison-" + s.Name
	for name, content := range files {
		h := &zip.FileHeader{Name: dir + "/" + name, Method: zip.Deflate, Modified: time.Now()}
		h.SetMode(0o600)
		f, err := z.CreateHeader(h)
		if err == nil {
			_, err = f.Write(content)
		}
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
	}
	if err := z.Close(); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", `attachment; filename="`+dir+`.zip"`)
	if _, err := w.Write(b.Bytes()); err == nil {
		s.mu.Lock()
		s.saved = true
		s.mu.Unlock()
	}
}

// finish ends the setup, once the keys were downloaded and the person says
// that they have them, and leads on to Garrison's own.
func (s *Server) finish(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	ok := s.phase == "keys" && s.saved && r.FormValue("kept") == "yes"
	if s.phase == "keys" && !ok {
		s.problem = "Download the keys and say that you keep them: nothing else has them once this page is gone."
	}
	s.mu.Unlock()
	if !ok {
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}
	link := s.Link()
	s.render(w, http.StatusOK, map[string]any{"View": "done", "Link": link, "Domain": s.Domain, "Address": local(r)})
	if f, is := w.(http.Flusher); is {
		f.Flush()
	}
	go func() {
		time.Sleep(2 * time.Second) // the answer goes out first
		for {
			err := s.Finish(context.Background())
			if err == nil {
				return
			}
			log.Printf("ending the setup: %v; again in 10 seconds", err)
			time.Sleep(10 * time.Second)
		}
	}()
}

// Serve serves the page over HTTPS until ctx ends.
func (s *Server) Serve(ctx context.Context, listen string) error {
	cert, err := tls.X509KeyPair([]byte(s.State.Cert), []byte(s.State.Key))
	if err != nil {
		return err
	}
	srv := &http.Server{Addr: listen, Handler: s.Handler(), ReadHeaderTimeout: 10 * time.Second,
		TLSConfig: &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12},
		ErrorLog:  log.New(io.Discard, "", 0)} // browsers that do not know the certificate yet
	go func() {
		<-ctx.Done()
		_ = srv.Close()
	}()
	if err := srv.ListenAndServeTLS("", ""); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

// ReadDir reads the files below dir, by their names there.
func ReadDir(dir string, names ...string) (map[string][]byte, error) {
	out := map[string][]byte{}
	for _, n := range names {
		b, err := os.ReadFile(filepath.Join(dir, n))
		if err != nil {
			return nil, err
		}
		out[n] = b
	}
	return out, nil
}

// Run runs a program, its output to out, its last line as the error's text.
func Run(ctx context.Context, env []string, out io.Writer, name string, args ...string) error {
	var last lastLine
	c := exec.CommandContext(ctx, name, args...)
	c.Env = append(os.Environ(), env...)
	c.Stdout, c.Stderr = out, io.MultiWriter(out, &last)
	if err := c.Run(); err != nil {
		if last.line != "" {
			return errors.New(last.line)
		}
		return fmt.Errorf("%s: %w", filepath.Base(name), err)
	}
	return nil
}

// lastLine keeps the last line that says something.
type lastLine struct {
	line string
	part string
}

func (l *lastLine) Write(p []byte) (int, error) {
	l.part += string(p)
	for {
		line, rest, ok := strings.Cut(l.part, "\n")
		if !ok {
			return len(p), nil
		}
		if strings.TrimSpace(line) != "" {
			l.line = strings.TrimSpace(line)
		}
		l.part = rest
	}
}
