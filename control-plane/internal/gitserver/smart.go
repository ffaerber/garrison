package gitserver

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/cgi"
	"os/exec"
	"strconv"
	"strings"
)

// Git over HTTPS: https://git.garrison.<domain>/<unit>/<repo>.git, through git
// http-backend. Pushes are checked here first: the commands at the start
// of the request name every ref and where it moves, so the rules of
// protected branches hold before any object arrives.

// refUpdate is one command of a push.
type refUpdate struct{ Old, New, Ref string }

func (u refUpdate) branch() (string, bool) { return strings.CutPrefix(u.Ref, "refs/heads/") }

// readCommands reads a receive-pack request's commands and capabilities
// from the pkt-lines before its flush.
func readCommands(r *bufio.Reader) ([]refUpdate, []string, []byte, error) {
	var raw bytes.Buffer
	var cmds []refUpdate
	var caps []string
	for {
		head := make([]byte, 4)
		if _, err := io.ReadFull(r, head); err != nil {
			return nil, nil, nil, err
		}
		raw.Write(head)
		n, err := strconv.ParseUint(string(head), 16, 16)
		if err != nil {
			return nil, nil, nil, fmt.Errorf("bad pkt-line")
		}
		if n == 0 {
			break
		}
		if n < 4 {
			return nil, nil, nil, fmt.Errorf("bad pkt-line")
		}
		line := make([]byte, n-4)
		if _, err := io.ReadFull(r, line); err != nil {
			return nil, nil, nil, err
		}
		raw.Write(line)
		s := strings.TrimSuffix(string(line), "\n")
		if strings.HasPrefix(s, "shallow ") || strings.HasPrefix(s, "push-cert") {
			continue
		}
		if c, cs, ok := strings.Cut(s, "\x00"); ok {
			s = c
			caps = strings.Fields(cs)
		}
		f := strings.Fields(s)
		if len(f) != 3 {
			continue
		}
		cmds = append(cmds, refUpdate{Old: f[0], New: f[1], Ref: f[2]})
	}
	return cmds, caps, raw.Bytes(), nil
}

func pkt(s string) []byte { return []byte(fmt.Sprintf("%04x%s", len(s)+4, s)) }

// refuse answers a push with every ref refused, why, as git shows it.
func refuse(w http.ResponseWriter, cmds []refUpdate, caps []string, why map[string]string) {
	var body bytes.Buffer
	body.Write(pkt("unpack ok\n"))
	for _, c := range cmds {
		reason := why[c.Ref]
		if reason == "" {
			reason = "another ref of this push was refused"
		}
		body.Write(pkt("ng " + c.Ref + " " + reason + "\n"))
	}
	body.WriteString("0000")
	out := body.Bytes()
	if hasCap(caps, "side-band-64k") || hasCap(caps, "side-band") {
		var sb bytes.Buffer
		for _, c := range cmds {
			if r := why[c.Ref]; r != "" {
				sb.Write(pkt("\x02" + "Garrison: " + c.Ref + ": " + r + "\n"))
			}
		}
		sb.Write(pkt("\x01" + string(out)))
		sb.WriteString("0000")
		out = sb.Bytes()
	}
	w.Header().Set("Content-Type", "application/x-git-receive-pack-result")
	w.Header().Set("Cache-Control", "no-cache")
	w.Write(out)
}

func hasCap(caps []string, c string) bool {
	for _, x := range caps {
		if x == c || strings.HasPrefix(x, c+"=") {
			return true
		}
	}
	return false
}

// gitHTTP serves /<unit>/<repo>.git/<what>.
func (s *Server) gitHTTP(w http.ResponseWriter, r *http.Request) {
	unit, rest, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/"), "/")
	name, what, ok := strings.Cut(rest, ".git/")
	if !ok && r.Method == http.MethodGet && s.App != "" {
		http.Redirect(w, r, s.pageOf(r.URL.Path), http.StatusFound)
		return
	}
	if !ok || ValidName(unit) != nil || ValidName(name) != nil {
		http.NotFound(w, r)
		return
	}
	push := what == "git-receive-pack" || (what == "info/refs" && r.URL.Query().Get("service") == "git-receive-pack")
	if what != "info/refs" && what != "git-upload-pack" && what != "git-receive-pack" {
		http.NotFound(w, r)
		return
	}
	c, err := s.caller(r)
	if err != nil || c == nil {
		w.Header().Set("WWW-Authenticate", `Basic realm="Garrison"`)
		http.Error(w, "sign in with your token: your name as the user, the token as the password", http.StatusUnauthorized)
		return
	}
	var repo *Repo
	var unitV *Unit
	err = s.Store.View(func(tx *Tx) (err error) {
		if repo, err = tx.Repo(unit, name); err != nil {
			return err
		}
		unitV, err = tx.Unit(repo.Unit)
		return err
	})
	if err != nil {
		http.Error(w, "no such repo", http.StatusNotFound)
		return
	}
	level := Admin
	if !c.Platform {
		level = LevelOf(c.Account, unitV, repo)
	}
	if level < Read || !c.inScope(repo.ID) {
		http.Error(w, "no such repo", http.StatusNotFound)
		return
	}
	if push && level < Write {
		http.Error(w, "you may read this repo, not push to it", http.StatusForbidden)
		return
	}
	body := io.Reader(r.Body)
	if r.Header.Get("Content-Encoding") == "gzip" {
		gz, err := gzip.NewReader(r.Body)
		if err != nil {
			http.Error(w, "bad gzip", http.StatusBadRequest)
			return
		}
		defer gz.Close()
		body = gz
		r.Header.Del("Content-Encoding")
	}
	var cmds []refUpdate
	var caps []string
	if what == "git-receive-pack" {
		br := bufio.NewReader(body)
		var raw []byte
		cmds, caps, raw, err = readCommands(br)
		if err != nil {
			http.Error(w, "bad push", http.StatusBadRequest)
			return
		}
		if why := s.checkPush(r.Context(), c, unitV, repo, cmds); len(why) > 0 {
			refuse(w, cmds, caps, why)
			return
		}
		body = io.MultiReader(bytes.NewReader(raw), br)
	}
	b := s.bare(repo)
	var before map[string]string
	if len(cmds) > 0 {
		before, _ = b.Branches(r.Context())
	}
	r.Body = io.NopCloser(body)
	r.ContentLength = -1
	// git sends a push over its buffer (1 MB) chunked, which Go's CGI
	// refuses (400): http-backend reads the body to its end anyway.
	r.TransferEncoding = nil
	h := &cgi.Handler{
		Path: gitPath(),
		Args: []string{"http-backend"},
		Dir:  s.Root,
		Env: append(gitEnv(),
			"GIT_PROJECT_ROOT="+s.Root,
			"GIT_HTTP_EXPORT_ALL=1",
			"GIT_HTTP_MAX_REQUEST_BUFFER=1000M",
			"REMOTE_USER="+c.Name(),
			fmt.Sprintf("PATH_INFO=/%d.git/%s", repo.ID, what),
		),
		Stderr: logWriter{},
	}
	r.URL.Path = fmt.Sprintf("/%d.git/%s", repo.ID, what)
	if len(cmds) == 0 {
		h.ServeHTTP(w, r)
		return
	}
	answer := &held{header: http.Header{}}
	h.ServeHTTP(answer, r)
	ctx := context.WithoutCancel(r.Context())
	s.afterPush(ctx, c, repo, before)
	var says []string
	for _, cmd := range cmds {
		base, ok := proposes(cmd.Ref)
		if !ok {
			continue
		}
		if at, _ := b.Resolve(ctx, cmd.Ref); at != cmd.New {
			continue // git refused it, and says so
		}
		say, err := s.propose(ctx, c, repo, unitV, cmd.Ref, base)
		if err != nil {
			log.Printf("git: %s: %s proposes to %s: %v", repo.Full(), c.Name(), base, err)
			say = "your commits arrived, but no change could be opened: " + err.Error()
		}
		says = append(says, say)
	}
	answer.send(w, caps, says)
}

type logWriter struct{}

func (logWriter) Write(p []byte) (int, error) {
	log.Printf("git http-backend: %s", strings.TrimSpace(string(p)))
	return len(p), nil
}

func gitPath() string {
	if p, err := exec.LookPath("git"); err == nil {
		return p
	}
	return "/usr/bin/git"
}

// checkPush says which refs of a push are refused, and why: a protected
// branch changes only by merges, unless its rule lets the caller push; it
// is never deleted; tags are for writers too. The first push to a repo
// without any branch may make a protected one, as there is nothing yet to
// propose a change to; git itself refuses it if another was faster.
func (s *Server) checkPush(ctx context.Context, c *Caller, u *Unit, r *Repo, cmds []refUpdate) map[string]string {
	why := map[string]string{}
	for _, cmd := range cmds {
		branch, isBranch := cmd.branch()
		if base, ok := proposes(cmd.Ref); ok {
			if ValidBranch(base) != nil || cmd.New == ZeroSHA {
				why[cmd.Ref] = "not a branch to propose to"
			} else if tip, _ := s.bare(r).Branch(ctx, base); tip == "" {
				why[cmd.Ref] = "there is no branch " + base + " to propose to yet: push it"
			}
			continue
		}
		if c.limited() {
			why[cmd.Ref] = "this token only proposes: git push origin HEAD:" + ForPrefix + "main"
			continue
		}
		if !isBranch {
			if !strings.HasPrefix(cmd.Ref, "refs/tags/") {
				why[cmd.Ref] = "only branches and tags may be pushed"
			}
			continue
		}
		if err := ValidBranch(branch); err != nil {
			why[cmd.Ref] = "not a valid branch name"
			continue
		}
		rule := r.Rule(branch)
		if rule == nil {
			continue
		}
		if cmd.New == ZeroSHA {
			why[cmd.Ref] = "a protected branch is never deleted"
			continue
		}
		if c.Account != nil && hasName(rule.Push, c.Account.Name) {
			continue
		}
		if cmd.Old == ZeroSHA {
			if has, err := s.bare(r).Branches(ctx); err == nil && len(has) == 0 {
				continue
			}
		}
		why[cmd.Ref] = "protected: it changes only by merging a change. Propose yours with: git push origin HEAD:" + ForPrefix + branch
	}
	return why
}

// pageOf is the app's page for a path of the server a browser opens (a
// change, a build, a unit):
// /<unit>/<repo>/changes/<n> the change's, /<unit>[/...] the unit's,
// anything else the app's start.
func (s *Server) pageOf(path string) string {
	app := strings.TrimSuffix(s.App, "/")
	p := strings.Split(strings.Trim(path, "/"), "/")
	if len(p) >= 4 && p[2] == "changes" && ValidName(p[0]) == nil && ValidName(p[1]) == nil {
		if n, err := strconv.Atoi(p[3]); err == nil && n > 0 {
			return fmt.Sprintf("%s/c/%s/%s/%d", app, p[0], p[1], n)
		}
	}
	if len(p) >= 4 && p[2] == "builds" && ValidName(p[0]) == nil && ValidName(p[1]) == nil {
		if n, err := strconv.Atoi(p[3]); err == nil && n > 0 {
			return fmt.Sprintf("%s/b/%s/%s/%d", app, p[0], p[1], n)
		}
	}
	if p[0] != "" && ValidName(p[0]) == nil {
		return app + "/u/" + strings.ToLower(p[0])
	}
	return app + "/"
}
