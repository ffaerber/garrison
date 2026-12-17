package gitserver

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Bare is one bare repository on disk, worked on with the git command.
type Bare struct{ Dir string }

// Ident is who made a commit.
type Ident struct {
	Name, Email string
	When        time.Time
}

func (i Ident) env(role string) []string {
	when := i.When
	if when.IsZero() {
		when = time.Now()
	}
	email := i.Email
	if email == "" {
		email = i.Name + "@garrison"
	}
	return []string{
		"GIT_" + role + "_NAME=" + i.Name,
		"GIT_" + role + "_EMAIL=" + email,
		"GIT_" + role + "_DATE=" + strconv.FormatInt(when.Unix(), 10) + " +0000",
	}
}

// gitEnv is the environment every git command runs in: no config of the
// machine or a person, no prompts.
func gitEnv(extra ...string) []string {
	env := []string{
		"PATH=" + os.Getenv("PATH"),
		"HOME=/nonexistent",
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_TERMINAL_PROMPT=0",
		"LC_ALL=C",
	}
	return append(env, extra...)
}

// ErrGit is a git command that failed.
type ErrGit struct {
	Args   []string
	Code   int
	Stderr string
}

func (e *ErrGit) Error() string {
	return fmt.Sprintf("git %s: exit %d: %s", strings.Join(e.Args, " "), e.Code, strings.TrimSpace(e.Stderr))
}

// run runs git in the repo with stdin, returning its output.
func (b *Bare) run(ctx context.Context, env []string, stdin []byte, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = b.Dir
	cmd.Env = gitEnv(append([]string{"GIT_DIR=" + b.Dir}, env...)...)
	if stdin != nil {
		cmd.Stdin = bytes.NewReader(stdin)
	}
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	if err := cmd.Run(); err != nil {
		code := -1
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			code = ee.ExitCode()
		}
		return out.Bytes(), &ErrGit{Args: args, Code: code, Stderr: errb.String()}
	}
	return out.Bytes(), nil
}

func (b *Bare) line(ctx context.Context, args ...string) (string, error) {
	out, err := b.run(ctx, nil, nil, args...)
	return strings.TrimSpace(string(out)), err
}

// Init makes the bare repository, with main as its default branch.
func (b *Bare) Init(ctx context.Context) error {
	if err := os.MkdirAll(filepath.Dir(b.Dir), 0o755); err != nil {
		return err
	}
	cmd := exec.CommandContext(ctx, "git", "init", "--bare", "--quiet", "--initial-branch=main", b.Dir)
	cmd.Env = gitEnv()
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("git init: %v: %s", err, out)
	}
	for _, kv := range [][2]string{
		{"http.receivepack", "true"},
		{"receive.fsckObjects", "true"},
		{"uploadpack.allowFilter", "true"},
		{"uploadpack.allowAnySHA1InWant", "false"},
		{"core.logAllRefUpdates", "true"},
	} {
		if _, err := b.run(ctx, nil, nil, "config", kv[0], kv[1]); err != nil {
			return err
		}
	}
	return nil
}

var shaRE = regexp.MustCompile(`^[0-9a-f]{40}([0-9a-f]{24})?$`)

// IsSHA tells whether s is a full object name.
func IsSHA(s string) bool { return shaRE.MatchString(s) }

// ZeroSHA is the name git gives a ref that does not exist.
const ZeroSHA = "0000000000000000000000000000000000000000"

// validRef accepts a branch or tag name, or a commit.
func validRef(ref string) error {
	if ref == "" || strings.HasPrefix(ref, "-") || strings.Contains(ref, "..") || strings.ContainsAny(ref, " ~^:?*[\\\x00") || strings.HasSuffix(ref, ".lock") || strings.HasSuffix(ref, "/") || strings.HasPrefix(ref, "/") {
		return fmt.Errorf("%w: ref %q", ErrInvalid, ref)
	}
	return nil
}

// ValidBranch accepts a branch name.
func ValidBranch(name string) error {
	if err := validRef(name); err != nil || strings.HasPrefix(name, "refs/") || name == "HEAD" || IsSHA(name) {
		return fmt.Errorf("%w: branch %q", ErrInvalid, name)
	}
	return nil
}

// Resolve gives the commit a branch, tag or commit names; ErrNotFound if
// none.
func (b *Bare) Resolve(ctx context.Context, ref string) (string, error) {
	if err := validRef(ref); err != nil {
		return "", err
	}
	for _, full := range []string{"refs/heads/" + ref, "refs/tags/" + ref, ref} {
		if full == ref && !IsSHA(ref) && !strings.HasPrefix(ref, "refs/") {
			continue
		}
		sha, err := b.line(ctx, "rev-parse", "--verify", "--quiet", "--end-of-options", full+"^{commit}")
		if err == nil && sha != "" {
			return sha, nil
		}
	}
	return "", fmt.Errorf("ref %s: %w", ref, ErrNotFound)
}

// Branch gives the commit of a branch, or "" if there is none.
func (b *Bare) Branch(ctx context.Context, name string) (string, error) {
	sha, err := b.line(ctx, "rev-parse", "--verify", "--quiet", "--end-of-options", "refs/heads/"+name)
	var ge *ErrGit
	if errors.As(err, &ge) {
		return "", nil
	}
	return sha, err
}

// Branches lists branches with their commits.
func (b *Bare) Branches(ctx context.Context) (map[string]string, error) {
	out, err := b.run(ctx, nil, nil, "for-each-ref", "--format=%(refname:lstrip=2) %(objectname)", "refs/heads/")
	if err != nil {
		return nil, err
	}
	m := map[string]string{}
	for _, l := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		if name, sha, ok := strings.Cut(l, " "); ok {
			m[name] = sha
		}
	}
	return m, nil
}

// SetRef moves ref from old ("" or ZeroSHA: it must not exist) to sha, or
// deletes it when sha is "", failing if someone moved it meanwhile.
func (b *Bare) SetRef(ctx context.Context, ref, sha, old string) error {
	if old == "" {
		old = ZeroSHA
	}
	var err error
	if sha == "" {
		_, err = b.run(ctx, nil, nil, "update-ref", "-d", ref, old)
	} else {
		_, err = b.run(ctx, nil, nil, "update-ref", ref, sha, old)
	}
	if err != nil {
		return fmt.Errorf("%w: %s moved meanwhile: %v", ErrConflict, ref, err)
	}
	return nil
}

// Entry is a file or folder in a tree.
type Entry struct {
	Name string `json:"name"`
	Path string `json:"path"`
	Type string `json:"type"` // file, dir, link, submodule
	Mode string `json:"mode"`
	SHA  string `json:"sha"`
	Size int64  `json:"size"`
}

func entryType(mode, kind string) string {
	switch {
	case kind == "tree":
		return "dir"
	case kind == "commit":
		return "submodule"
	case mode == "120000":
		return "link"
	}
	return "file"
}

// lsTree lists the entries at path in commit (recursive: every file below).
func (b *Bare) lsTree(ctx context.Context, commit, path string, recursive bool) ([]Entry, error) {
	args := []string{"ls-tree", "-z", "--long", "--full-tree"}
	if recursive {
		args = append(args, "-r")
	}
	args = append(args, "--end-of-options", commit)
	if path != "" {
		args = append(args, "--", path)
	}
	out, err := b.run(ctx, nil, nil, args...)
	if err != nil {
		return nil, err
	}
	var entries []Entry
	for _, rec := range strings.Split(string(out), "\x00") {
		meta, p, ok := strings.Cut(rec, "\t")
		if !ok {
			continue
		}
		f := strings.Fields(meta)
		if len(f) < 4 {
			continue
		}
		size, _ := strconv.ParseInt(f[3], 10, 64)
		entries = append(entries, Entry{Name: filepath.Base(p), Path: p, Type: entryType(f[0], f[1]), Mode: f[0], SHA: f[2], Size: size})
	}
	return entries, nil
}

// Stat gives what is at path in commit: a file's entry, or a folder's
// (path "" is the root).
func (b *Bare) Stat(ctx context.Context, commit, path string) (*Entry, error) {
	if path == "" {
		return &Entry{Type: "dir"}, nil
	}
	entries, err := b.lsTree(ctx, commit, path, false)
	if err != nil {
		return nil, err
	}
	for _, e := range entries {
		if e.Path == path {
			return &e, nil
		}
	}
	return nil, fmt.Errorf("%s: %w", path, ErrNotFound)
}

// List lists a folder of commit.
func (b *Bare) List(ctx context.Context, commit, dir string) ([]Entry, error) {
	p := ""
	if dir != "" {
		p = strings.TrimSuffix(dir, "/") + "/"
	}
	return b.lsTree(ctx, commit, p, false)
}

// Tree lists every file of commit.
func (b *Bare) Tree(ctx context.Context, commit string) ([]Entry, error) {
	return b.lsTree(ctx, commit, "", true)
}

// Blob reads an object's content.
func (b *Bare) Blob(ctx context.Context, sha string) ([]byte, error) {
	return b.run(ctx, nil, nil, "cat-file", "blob", sha)
}

// Read reads the file at path in commit.
func (b *Bare) Read(ctx context.Context, commit, path string) ([]byte, error) {
	e, err := b.Stat(ctx, commit, path)
	if err != nil {
		return nil, err
	}
	if e.Type != "file" && e.Type != "link" {
		return nil, fmt.Errorf("%w: %s is a %s", ErrInvalid, path, e.Type)
	}
	return b.Blob(ctx, e.SHA)
}

// FileChange is one file written or removed by a commit.
type FileChange struct {
	Path    string `json:"path"`
	Content []byte `json:"content,omitempty"` // nil with Delete
	Delete  bool   `json:"delete,omitempty"`
	// Executable sets the file's mode to 755.
	Executable bool `json:"executable,omitempty"`
}

// Commit makes a commit on top of parent ("": the first) with files
// changed and patch applied, without a work tree, and returns it. The
// tree must change unless allowEmpty.
func (b *Bare) Commit(ctx context.Context, parent string, files []FileChange, patch []byte, message string, author Ident, allowEmpty bool) (string, error) {
	idx, err := os.CreateTemp("", "garrison-index-*")
	if err != nil {
		return "", err
	}
	idx.Close()
	os.Remove(idx.Name()) // git makes it
	defer os.Remove(idx.Name())
	env := []string{"GIT_INDEX_FILE=" + idx.Name()}
	if parent != "" {
		if _, err := b.run(ctx, env, nil, "read-tree", parent); err != nil {
			return "", err
		}
	} else if _, err := b.run(ctx, env, nil, "read-tree", "--empty"); err != nil {
		return "", err
	}
	// One line per file for update-index --index-info: mode 0 removes it.
	var info bytes.Buffer
	for _, f := range files {
		if err := validPath(f.Path); err != nil {
			return "", err
		}
		if f.Delete {
			fmt.Fprintf(&info, "0 %s\t%s\x00", ZeroSHA, f.Path)
			continue
		}
		sha, err := b.run(ctx, nil, f.Content, "hash-object", "-w", "--stdin")
		if err != nil {
			return "", err
		}
		mode := "100644"
		if f.Executable {
			mode = "100755"
		}
		fmt.Fprintf(&info, "%s %s\t%s\x00", mode, strings.TrimSpace(string(sha)), f.Path)
	}
	if info.Len() > 0 {
		if _, err := b.run(ctx, env, info.Bytes(), "update-index", "-z", "--index-info"); err != nil {
			return "", err
		}
	}
	if len(patch) > 0 {
		if _, err := b.run(ctx, env, patch, "apply", "--cached", "--whitespace=nowarn", "-"); err != nil {
			return "", fmt.Errorf("%w: the patch does not apply: %v", ErrConflict, err)
		}
	}
	tree, err := b.run(ctx, env, nil, "write-tree")
	if err != nil {
		return "", err
	}
	t := strings.TrimSpace(string(tree))
	if parent != "" && !allowEmpty {
		old, err := b.line(ctx, "rev-parse", parent+"^{tree}")
		if err != nil {
			return "", err
		}
		if old == t {
			return "", fmt.Errorf("%w: nothing changes", ErrInvalid)
		}
	}
	return b.commitTree(ctx, t, message, author, parent)
}

func (b *Bare) commitTree(ctx context.Context, tree, message string, author Ident, parents ...string) (string, error) {
	args := []string{"commit-tree", tree}
	for _, p := range parents {
		if p != "" {
			args = append(args, "-p", p)
		}
	}
	env := append(author.env("AUTHOR"), author.env("COMMITTER")...)
	out, err := b.run(ctx, env, []byte(message), args...)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(out)), nil
}

// IsAncestor tells whether a is an ancestor of (or is) b.
func (b *Bare) IsAncestor(ctx context.Context, a, c string) (bool, error) {
	_, err := b.run(ctx, nil, nil, "merge-base", "--is-ancestor", a, c)
	var ge *ErrGit
	if errors.As(err, &ge) && ge.Code == 1 {
		return false, nil
	}
	return err == nil, err
}

// MergeBase is the best common ancestor of a and c, or "".
func (b *Bare) MergeBase(ctx context.Context, a, c string) (string, error) {
	out, err := b.line(ctx, "merge-base", a, c)
	var ge *ErrGit
	if errors.As(err, &ge) && ge.Code == 1 {
		return "", nil
	}
	return out, err
}

// Merge makes the merge commit of head into base, or says which files
// conflict (ErrConflict). A head that already is in base gives "".
func (b *Bare) Merge(ctx context.Context, base, head, message string, by Ident) (string, error) {
	if in, err := b.IsAncestor(ctx, head, base); err != nil || in {
		return "", err
	}
	out, err := b.run(ctx, nil, nil, "merge-tree", "--write-tree", "--name-only", "--no-messages", base, head)
	var ge *ErrGit
	if errors.As(err, &ge) && ge.Code == 1 {
		lines := strings.Split(strings.TrimSpace(string(out)), "\n")
		return "", fmt.Errorf("%w: these files conflict: %s", ErrConflict, strings.Join(lines[1:], ", "))
	}
	if err != nil {
		return "", err
	}
	tree := strings.SplitN(strings.TrimSpace(string(out)), "\n", 2)[0]
	return b.commitTree(ctx, tree, message, by, base, head)
}

// Diff is the unified diff of what head changes since its merge base with
// base (as a change shows it).
func (b *Bare) Diff(ctx context.Context, base, head string) ([]byte, error) {
	return b.run(ctx, nil, nil, "diff", "--no-color", "--no-ext-diff", "--find-renames", base+"..."+head, "--")
}

// ChangedFile is a file a diff touches.
type ChangedFile struct {
	Path      string `json:"path"`
	Status    string `json:"status"` // added, modified, deleted, renamed
	Additions int    `json:"additions"`
	Deletions int    `json:"deletions"`
}

// Files lists the files that head changes since its merge base with base.
func (b *Bare) Files(ctx context.Context, base, head string) ([]ChangedFile, error) {
	names, err := b.run(ctx, nil, nil, "diff", "-z", "--name-status", "--find-renames", base+"..."+head, "--")
	if err != nil {
		return nil, err
	}
	stats, err := b.run(ctx, nil, nil, "diff", "-z", "--numstat", "--find-renames", base+"..."+head, "--")
	if err != nil {
		return nil, err
	}
	var out []ChangedFile
	parts := strings.Split(string(names), "\x00")
	for i := 0; i+1 < len(parts); {
		st := parts[i]
		f := ChangedFile{Path: parts[i+1]}
		i += 2
		switch st[:1] {
		case "A":
			f.Status = "added"
		case "D":
			f.Status = "deleted"
		case "R", "C":
			f.Status = "renamed"
			if i < len(parts) {
				f.Path = parts[i]
				i++
			}
		default:
			f.Status = "modified"
		}
		out = append(out, f)
	}
	// numstat -z: "add\tdel\tpath\0", or for renames "add\tdel\t\0old\0new\0".
	ps := strings.Split(string(stats), "\x00")
	for i := 0; i < len(ps); i++ {
		f := strings.SplitN(ps[i], "\t", 3)
		if len(f) < 3 {
			continue
		}
		p := f[2]
		if p == "" && i+2 < len(ps) {
			p = ps[i+2]
			i += 2
		}
		add, _ := strconv.Atoi(f[0])
		del, _ := strconv.Atoi(f[1])
		for j := range out {
			if out[j].Path == p {
				out[j].Additions, out[j].Deletions = add, del
			}
		}
	}
	return out, nil
}

// CommitInfo is a commit as the log shows it.
type CommitInfo struct {
	SHA     string    `json:"sha"`
	Message string    `json:"message"`
	Author  string    `json:"author"`
	Email   string    `json:"email"`
	When    time.Time `json:"when"`
	Parents []string  `json:"parents"`
}

// Log lists up to n commits reachable from ref, newest first, those
// changing path if given.
func (b *Bare) Log(ctx context.Context, ref, path string, n int) ([]CommitInfo, error) {
	args := []string{"log", "-z", fmt.Sprintf("--max-count=%d", n), "--format=%H%x1f%P%x1f%an%x1f%ae%x1f%at%x1f%B", "--end-of-options", ref}
	if path != "" {
		args = append(args, "--", path)
	}
	out, err := b.run(ctx, nil, nil, args...)
	if err != nil {
		return nil, err
	}
	var commits []CommitInfo
	for _, rec := range strings.Split(string(out), "\x00") {
		f := strings.SplitN(rec, "\x1f", 6)
		if len(f) < 6 {
			continue
		}
		at, _ := strconv.ParseInt(f[4], 10, 64)
		commits = append(commits, CommitInfo{SHA: strings.TrimSpace(f[0]), Parents: strings.Fields(f[1]), Author: f[2], Email: f[3], When: time.Unix(at, 0).UTC(), Message: strings.TrimRight(f[5], "\n")})
	}
	return commits, nil
}

// Tag makes a lightweight tag at commit.
func (b *Bare) Tag(ctx context.Context, name, commit string) error {
	if err := ValidBranch(name); err != nil {
		return fmt.Errorf("%w: tag %q", ErrInvalid, name)
	}
	return b.SetRef(ctx, "refs/tags/"+name, commit, "")
}

// AnnotatedTag makes the tag name at commit with message, by who; an
// existing tag of that name is refused.
func (b *Bare) AnnotatedTag(ctx context.Context, name, commit, message string, who Ident) error {
	if err := ValidBranch(name); err != nil {
		return fmt.Errorf("%w: tag %q", ErrInvalid, name)
	}
	if _, err := b.run(ctx, who.env("COMMITTER"), []byte(message), "tag", "-a", "-F", "-", "--end-of-options", name, commit); err != nil {
		if strings.Contains(err.Error(), "already exists") {
			return fmt.Errorf("%w: tag %s", ErrExists, name)
		}
		return err
	}
	return nil
}

// TagInfo is a tag: a release of a repo, when its name is a version.
type TagInfo struct {
	Name    string    `json:"name"`
	SHA     string    `json:"sha"`     // the commit it names
	Message string    `json:"message"` // an annotated tag's text
	When    time.Time `json:"when"`
}

// Tags lists the tags, newest first.
func (b *Bare) Tags(ctx context.Context) ([]TagInfo, error) {
	out, err := b.run(ctx, nil, nil, "for-each-ref", "--sort=-creatordate",
		"--format=%(refname:strip=2)%00%(*objectname)%00%(objectname)%00%(creatordate:unix)%00%(contents)%01", "refs/tags")
	if err != nil {
		return nil, err
	}
	var tags []TagInfo
	for _, rec := range strings.Split(string(out), "\x01") {
		f := strings.SplitN(strings.TrimPrefix(rec, "\n"), "\x00", 5)
		if len(f) < 5 || f[0] == "" {
			continue
		}
		t := TagInfo{Name: f[0], SHA: f[1], Message: strings.TrimSpace(f[4])}
		if t.SHA == "" {
			t.SHA = f[2] // a lightweight tag names the commit itself
		}
		if sec, err := strconv.ParseInt(f[3], 10, 64); err == nil {
			t.When = time.Unix(sec, 0).UTC()
		}
		tags = append(tags, t)
	}
	return tags, nil
}

// validPath accepts a relative path inside a repo.
func validPath(p string) error {
	if p == "" || strings.HasPrefix(p, "/") || strings.Contains(p, "\\") || strings.ContainsRune(p, 0) || len(p) > 1000 {
		return fmt.Errorf("%w: path %q", ErrInvalid, p)
	}
	for _, part := range strings.Split(p, "/") {
		if part == "" || part == "." || part == ".." || strings.EqualFold(part, ".git") {
			return fmt.Errorf("%w: path %q", ErrInvalid, p)
		}
	}
	return nil
}
