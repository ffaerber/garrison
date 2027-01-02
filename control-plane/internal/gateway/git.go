package gateway

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	"garrison/control-plane/internal/agents"
	"garrison/control-plane/internal/changes"
	"garrison/control-plane/internal/gitserver"
	"garrison/control-plane/internal/stack"
	"garrison/templates"

	"gopkg.in/yaml.v3"
)

// Git uses Garrison's Git server (internal/gitserver), acting as a
// given person: the server then checks that person's own rights, so the
// gateway and its agents can never do more than the person could.
type Git struct {
	Git *gitserver.Client
	// User is the platform's own account, which merges what agents decide
	// and writes the secrets.
	User string
	// Place checks where an environment's data would be, its own on the
	// machine own ("": where it is now), as apply.PlaceEnvAt: the approval
	// check refuses a stack it refuses.
	Place func(ctx context.Context, s *stack.Stack, env, own string) error

	privacy privacy // which repos are private, for a few seconds
}

// as is the Git server's client acting as person ("": the platform).
func (g *Git) as(person string) *gitserver.Client {
	if person == "" {
		return g.Git
	}
	return g.Git.As(person)
}

// ErrForbidden means the Git server refused the person.
var ErrForbidden = changes.ErrForbidden

// ErrInvalid marks a request the gateway refuses before asking anyone.
var ErrInvalid = errors.New("invalid request")

// gerr turns the Git server's refusal into ErrForbidden; other errors stay.
func gerr(err error) error {
	if err != nil && errors.Is(err, gitserver.ErrForbidden) {
		return fmt.Errorf("%w: %s", ErrForbidden, err.Error())
	}
	return err
}

// notFound tells whether the Git server answered that there is no such
// thing, or none the person may see.
func notFound(err error) bool { return errors.Is(err, gitserver.ErrNotFound) }

// raw reads a file of org/repo at ref ("": main) as person ("": the
// platform); found is false if there is none, or none they may see.
func (g *Git) raw(ctx context.Context, as, org, repo, path, ref string) (content string, found bool, err error) {
	data, err := g.as(as).Read(ctx, org, repo, path, ref)
	if notFound(err) {
		return "", false, nil
	}
	if err != nil {
		return "", false, gerr(err)
	}
	return string(data), true, nil
}

var (
	repoName = regexp.MustCompile(`^[A-Za-z0-9._-]{1,100}$`)
	userName = regexp.MustCompile(`^[A-Za-z0-9._-]{1,64}$`)
)

// validOrg accepts a unit's name.
func validOrg(o string) error {
	if !userName.MatchString(o) || o == "." || o == ".." {
		return fmt.Errorf("%w: unit %q", ErrInvalid, o)
	}
	return nil
}

func validRepo(r string) error {
	if !repoName.MatchString(r) || r == "." || r == ".." {
		return fmt.Errorf("%w: repo name %q", ErrInvalid, r)
	}
	return nil
}

// validPath accepts a relative path inside a repo.
func validPath(p string) error {
	if p == "" {
		return nil
	}
	if strings.HasPrefix(p, "/") || strings.Contains(p, "\\") || len(p) > 300 {
		return fmt.Errorf("%w: path %q", ErrInvalid, p)
	}
	for _, part := range strings.Split(p, "/") {
		if part == "" || part == "." || part == ".." {
			return fmt.Errorf("%w: path %q", ErrInvalid, p)
		}
	}
	return nil
}

func escapePath(p string) string {
	parts := strings.Split(p, "/")
	for i, s := range parts {
		parts[i] = url.PathEscape(s)
	}
	return strings.Join(parts, "/")
}

type Unit struct {
	Name        string `json:"name"`
	Description string `json:"description"`
}

// Units lists every unit: people see the units' names, as the syncs treat
// a unit that is not listed as gone.
func (g *Git) Units(ctx context.Context, as string) ([]Unit, error) {
	units, err := g.as(as).Units(ctx)
	if err != nil {
		return nil, gerr(err)
	}
	out := []Unit{}
	for _, u := range units {
		out = append(out, Unit{Name: u.Name, Description: u.Description})
	}
	return out, nil
}

type Repo struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Empty       bool   `json:"empty"`
	Archived    bool   `json:"archived"`
	Private     bool   `json:"private"`
	// DeleteMerged: a merge deletes the change's branch by default.
	DeleteMerged bool `json:"delete_merged"`
}

// Repos lists the unit's repos as person sees them.
func (g *Git) Repos(ctx context.Context, as, org string) ([]Repo, error) {
	if err := validOrg(org); err != nil {
		return nil, err
	}
	repos, err := g.as(as).Repos(ctx, org)
	if err != nil {
		return nil, gerr(err)
	}
	var out []Repo
	for _, r := range repos {
		out = append(out, Repo{Name: r.Name, Description: r.Description, Empty: r.Empty, Archived: r.Archived, Private: r.Private, DeleteMerged: !r.KeepBranches})
	}
	return out, nil
}

type Entry struct {
	Name string `json:"name"`
	Path string `json:"path"`
	Type string `json:"type"` // file, dir
	Size int    `json:"size"`
}

// List lists a directory of a repo's default branch.
func (g *Git) List(ctx context.Context, as, org, repo, path string) ([]Entry, error) {
	if err := validOrg(org); err != nil {
		return nil, err
	}
	if err := validRepo(repo); err != nil {
		return nil, err
	}
	if err := validPath(path); err != nil {
		return nil, err
	}
	f, err := g.as(as).File(ctx, org, repo, path, "")
	if err != nil {
		return nil, gerr(err)
	}
	if f.Type != "dir" {
		return []Entry{{Name: f.Name, Path: f.Path, Type: f.Type, Size: int(f.Size)}}, nil
	}
	entries := []Entry{}
	for _, e := range f.Entries {
		entries = append(entries, Entry{Name: e.Name, Path: e.Path, Type: e.Type, Size: int(e.Size)})
	}
	return entries, nil
}

// Read returns a file of a repo's default branch.
func (g *Git) Read(ctx context.Context, as, org, repo, path string) (string, error) {
	if err := validOrg(org); err != nil {
		return "", err
	}
	if err := validRepo(repo); err != nil {
		return "", err
	}
	if err := validPath(path); err != nil || path == "" {
		return "", fmt.Errorf("%w: path %q", ErrInvalid, path)
	}
	data, err := g.as(as).Read(ctx, org, repo, path, "")
	return string(data), gerr(err)
}

type Change struct {
	Unit   string `json:"unit"`
	Repo   string `json:"repo"`
	Number int    `json:"number"`
	Title  string `json:"title"`
	Body   string `json:"body"`
	Author string `json:"author"`
	URL    string `json:"url"`
	Diff   string `json:"diff,omitempty"`
	// Checks are its head's, each as "build success".
	Checks []string `json:"checks,omitempty"`
}

// CanWrite tells whether person may push to a repo, and so propose a
// change to it: ErrForbidden if not.
func (g *Git) CanWrite(ctx context.Context, as, org, repo string) error {
	if err := validOrg(org); err != nil {
		return err
	}
	if err := validRepo(repo); err != nil {
		return err
	}
	r, err := g.as(as).Repo(ctx, org, repo)
	if notFound(err) {
		return ErrForbidden // the server hides what a person may not see
	}
	if err != nil {
		return gerr(err)
	}
	if r.Level < gitserver.Write {
		return ErrForbidden
	}
	return nil
}

// CanRead tells whether person may read a repo: ErrForbidden if not.
func (g *Git) CanRead(ctx context.Context, as, org, repo string) error {
	if err := validOrg(org); err != nil {
		return err
	}
	if err := validRepo(repo); err != nil {
		return err
	}
	_, err := g.as(as).Repo(ctx, org, repo)
	if notFound(err) {
		return ErrForbidden
	}
	return gerr(err)
}

// ChangeBranch is the prefix of the branches agents' changes go on; only
// such branches can be added to, never main or an environment's branch.
const ChangeBranch = "change/"

// PublicBranch is the prefix of the branches of what a public agent
// (agents.Agent.Public, the herald) writes for the public: public/<agent>/.
// No agent merges them; a person does, even where the unit's agents decide.
const PublicBranch = "public/"

var branchName = regexp.MustCompile(`^[A-Za-z0-9._/-]{1,200}$`)

// MaxPatch is the largest patch ProposePatch takes.
const MaxPatch = 8 << 20

// Proposal is a patch to propose.
type Proposal struct {
	Org, Repo   string
	Base        string   // the branch it is for; default main
	Branch      string   // an earlier change's branch to add to; empty for a new one
	Fresh       string   // the new branch's name, for a new change
	Prefixes    []string // the branches that may be added to
	Patch       string   // as git diff --binary prints it
	Title       string
	Description string
	Note        string // the gateway's line on whom it is for: in a new pull request, and a comment for each addition
}

// ProposePatch applies a patch (git diff, binary files too) as the account
// as: on a new branch from base with a new pull request, or, given branch,
// on top of an earlier change, whose pull request then shows it. Like
// Propose, it never touches base itself.
func (g *Git) ProposePatch(ctx context.Context, as string, pp Proposal) (Change, string, error) {
	org, repo, base, branch, patch, title, description := pp.Org, pp.Repo, pp.Base, pp.Branch, pp.Patch, pp.Title, pp.Description
	if err := g.CanWrite(ctx, as, org, repo); err != nil {
		return Change{}, "", err
	}
	if base == "" {
		base = "main"
	}
	if !branchName.MatchString(base) || strings.Contains(base, "..") {
		return Change{}, "", fmt.Errorf("%w: base branch %q", ErrInvalid, base)
	}
	if len(pp.Prefixes) == 0 {
		pp.Prefixes = []string{ChangeBranch}
	}
	if branch != "" && (!slices.ContainsFunc(pp.Prefixes, func(p string) bool { return strings.HasPrefix(branch, p) }) || !branchName.MatchString(branch) || strings.Contains(branch, "..")) {
		return Change{}, "", fmt.Errorf("%w: branch %q: only branches of earlier changes, %s..., can be added to", ErrInvalid, branch, strings.Join(pp.Prefixes, "... or "))
	}
	if strings.TrimSpace(patch) == "" {
		return Change{}, "", fmt.Errorf("%w: the patch is empty", ErrInvalid)
	}
	if len(patch) > MaxPatch {
		return Change{}, "", fmt.Errorf("%w: the patch is larger than %d MB", ErrInvalid, MaxPatch>>20)
	}
	if strings.TrimSpace(title) == "" {
		return Change{}, "", fmt.Errorf("%w: a change needs a title", ErrInvalid)
	}
	in := gitserver.CommitIn{Message: title, Patch: patch}
	added := branch != ""
	if !added {
		branch = pp.Fresh
		if branch == "" {
			branch = fmt.Sprintf("%s%s-%d", ChangeBranch, as, time.Now().UnixNano()/1e6)
		}
		in.Branch, in.NewBranch = base, branch
	} else {
		in.Branch = branch
	}
	git := g.as(as)
	if _, err := git.Commit(ctx, org, repo, in); err != nil {
		return Change{}, "", fmt.Errorf("the patch does not apply: %w", gerr(err))
	}
	open, err := git.Changes(ctx, org, repo, gitserver.ChangeQuery{Head: branch})
	if err != nil {
		return Change{}, "", gerr(err)
	}
	for _, c := range open {
		if added && pp.Note != "" {
			git.Comment(ctx, org, repo, c.Number, "Changes added, "+strings.ToLower(pp.Note[:1])+pp.Note[1:])
		}
		return Change{Unit: org, Repo: repo, Number: int(c.Number), Title: c.Title, Body: c.Body, Author: as, URL: c.URL}, branch, nil
	}
	body := description
	if pp.Note != "" {
		body = strings.TrimSpace(description + "\n\n" + pp.Note)
	}
	c, err := git.OpenChange(ctx, org, repo, gitserver.ChangeIn{Head: branch, Base: base, Title: title, Body: body})
	if err != nil {
		return Change{}, "", gerr(err)
	}
	return Change{Unit: org, Repo: repo, Number: int(c.Number), Title: title, Body: description, Author: as, URL: c.URL}, branch, nil
}

// Propose writes one file on a new branch, as person, and opens a pull
// request for it. Nothing reaches main, and so the cluster, until a person
// allowed to merges it; the gateway cannot merge.
// branch names the new branch (empty: change/<as>-<time>); note, if set,
// ends the pull request's description (whom it was asked for).
func (g *Git) Propose(ctx context.Context, as, org, repo, path, content, title, description, branch, note string) (Change, error) {
	if err := validOrg(org); err != nil {
		return Change{}, err
	}
	if err := validRepo(repo); err != nil {
		return Change{}, err
	}
	if err := validPath(path); err != nil || path == "" {
		return Change{}, fmt.Errorf("%w: path %q", ErrInvalid, path)
	}
	if strings.TrimSpace(title) == "" {
		return Change{}, fmt.Errorf("%w: a change needs a title", ErrInvalid)
	}
	if branch == "" {
		branch = fmt.Sprintf("%s%s-%d", ChangeBranch, as, time.Now().UnixNano()/1e6)
	}
	if note != "" {
		description = strings.TrimSpace(description + "\n\n" + note)
	}
	git := g.as(as)
	if _, err := git.Commit(ctx, org, repo, gitserver.CommitIn{Branch: "main", NewBranch: branch, Message: title,
		Files: []gitserver.FileChange{{Path: path, Content: []byte(content)}}}); err != nil {
		return Change{}, gerr(err)
	}
	c, err := git.OpenChange(ctx, org, repo, gitserver.ChangeIn{Head: branch, Base: "main", Title: title, Body: description})
	if err != nil {
		return Change{}, gerr(err)
	}
	return Change{Unit: org, Repo: repo, Number: int(c.Number), Title: title, Body: description, Author: as, URL: c.URL}, nil
}

// Changes lists the unit's open changes, with their diffs.
func (g *Git) Changes(ctx context.Context, as, org string) ([]Change, error) {
	repos, err := g.Repos(ctx, as, org)
	if err != nil {
		return nil, err
	}
	git := g.as(as)
	var out []Change
	for _, r := range repos {
		if r.Empty {
			continue
		}
		open, err := git.Changes(ctx, org, r.Name, gitserver.ChangeQuery{})
		if err != nil {
			return nil, gerr(err)
		}
		for _, p := range open {
			c := Change{Unit: org, Repo: r.Name, Number: int(p.Number), Title: p.Title, Body: p.Body, Author: p.Author, URL: p.URL}
			c.Diff, _ = git.Diff(ctx, org, r.Name, p.Number)
			if checks, err := git.Checks(ctx, org, r.Name, p.HeadSHA); err == nil {
				for _, k := range checks {
					c.Checks = append(c.Checks, k.Context+" "+k.State)
				}
			}
			out = append(out, c)
		}
	}
	return out, nil
}

func b64(s string) string { return base64.StdEncoding.EncodeToString([]byte(s)) }

// Exists tells whether the repo org/repo exists.
func (g *Git) Exists(ctx context.Context, org, repo string) (bool, error) {
	if err := validOrg(org); err != nil {
		return false, err
	}
	if err := validRepo(repo); err != nil {
		return false, err
	}
	_, err := g.Git.Repo(ctx, org, repo)
	if notFound(err) {
		return false, nil
	}
	return err == nil, err
}

// isRoot tells whether the account is a root admin.
func (g *Git) isRoot(ctx context.Context, as string) bool {
	a, err := g.Git.Account(ctx, as)
	return err == nil && a.Root
}

// CreateUnit makes a unit, as person: only root admins may. Its creator
// is its first admin; the members sync then makes its config repo.
func (g *Git) CreateUnit(ctx context.Context, as, name, description string) (string, error) {
	if err := validOrg(name); err != nil {
		return "", err
	}
	if len(name) > 40 || strings.ToLower(name) != name || strings.ContainsAny(name, "._") {
		return "", fmt.Errorf("%w: a unit's name is lowercase letters, digits and dashes, at most 40: %q", ErrInvalid, name)
	}
	if slices.Contains(g.reservedHostnames(ctx), name) {
		return "", fmt.Errorf("%w: %q is kept for Garrison's own pages (%s.<domain>): choose another name", ErrInvalid, name, name)
	}
	if !g.isRoot(ctx, as) {
		return "", refused{as + " may not make units: only root admins may"}
	}
	if _, err := g.Git.Unit(ctx, name); err == nil {
		return "", fmt.Errorf("%w: there is a unit %q already", ErrInvalid, name)
	} else if !notFound(err) {
		return "", err
	}
	if _, err := g.Git.Account(ctx, name); err == nil {
		return "", fmt.Errorf("%w: there is a person or agent %q already", ErrInvalid, name)
	}
	if _, err := g.Git.PutUnit(ctx, name, gitserver.UnitIn{Description: &description, Admins: []string{as}, Members: []string{}}); err != nil {
		return "", err
	}
	return name, nil
}

// CreateRepo makes an empty repo in a unit, as person: the Git server lets
// the unit's admins and the root admins. It starts with a README on main,
// so changes can be proposed to it; nothing in it runs until a stack in the
// unit's config names it as its source.
func (g *Git) CreateRepo(ctx context.Context, as, org, repo, description string, private bool, template string) (string, error) {
	if err := validOrg(org); err != nil {
		return "", err
	}
	files := templates.AppFiles(template, org, repo)
	if template != "" && files == nil {
		return "", fmt.Errorf("%w: there is no template %q; there are: %s", ErrInvalid, template, strings.Join(templates.Apps(), ", "))
	}
	if err := validRepo(repo); err != nil {
		return "", err
	}
	if repo == ConfigRepo {
		return "", fmt.Errorf("%w: config is made with the unit", ErrInvalid)
	}
	if err := stack.PartName(org, repo); err != nil {
		return "", fmt.Errorf("%w: %w", ErrInvalid, err)
	}
	if strings.ToLower(repo) != repo || len(repo) > 40 || strings.ContainsAny(repo, "._") {
		return "", fmt.Errorf("%w: a repo's name is lowercase letters, digits and dashes, at most 40, as it may become a hostname: %q", ErrInvalid, repo)
	}
	git := g.as(as)
	existing, err := g.Git.Repo(ctx, org, repo)
	switch {
	case err == nil && files != nil && g.bare(ctx, as, org, repo):
		// Made empty a moment ago, its template forgotten: filled now.
	case err == nil && files == nil && g.bare(ctx, as, org, repo):
		// The operator forgot the template, was told to call again with
		// it, and called 60 times without it: the way out goes with the
		// refusal.
		return "", fmt.Errorf("%w: %s/%s exists already, empty but for its README: to fill it from a template, call create_repo again with template set to one of %s; else propose its files", ErrInvalid, org, repo, strings.Join(templates.Apps(), ", "))
	case err == nil:
		return "", fmt.Errorf("%w: %s/%s exists already", ErrInvalid, org, repo)
	case !notFound(err):
		return "", err
	default:
		if _, err := g.Git.Unit(ctx, org); notFound(err) {
			return "", fmt.Errorf("%w: there is no unit %s", ErrInvalid, org)
		}
		existing, err = git.PutRepo(ctx, org, repo, gitserver.RepoIn{Description: &description, Private: &private})
		if errors.Is(err, gitserver.ErrForbidden) {
			return "", refused{fmt.Sprintf("%s may not make repos in %s: its admins and root admins may", as, org)}
		}
		if err != nil {
			return "", err
		}
		readme := "# " + repo + "\n"
		if description != "" {
			readme += "\n" + description + "\n"
		}
		if _, err := git.Commit(ctx, org, repo, gitserver.CommitIn{Branch: "main", Message: "Initial commit",
			Files: []gitserver.FileChange{{Path: "README.md", Content: []byte(readme)}}}); err != nil {
			return "", fmt.Errorf("the repo %s/%s is made, but not its README: %w", org, repo, err)
		}
	}
	if files != nil {
		var changes []gitserver.FileChange
		for _, p := range sortedKeys(files) {
			changes = append(changes, gitserver.FileChange{Path: p, Content: []byte(files[p])})
		}
		// As the person, who may write to the repo they just made.
		if _, err := git.Commit(ctx, org, repo, gitserver.CommitIn{Branch: "main", Message: "Start from the template " + template, Files: changes}); err != nil {
			return "", fmt.Errorf("the repo %s/%s is made, but its template's files are not: %w", org, repo, gerr(err))
		}
	}
	return existing.URL, nil
}

// bare: whether org/repo holds nothing but the README it was made with,
// as create_repo without a template leaves it, so that a template may
// still fill it.
func (g *Git) bare(ctx context.Context, as, org, repo string) bool {
	entries, err := g.List(ctx, as, org, repo, "")
	return err == nil && len(entries) == 1 && entries[0].Name == "README.md"
}

// environment is a branch of a repo that an app deploys, as stacks/*.yaml
// in the unit's config on main says: Host is its hostname below the domain, <label>.<unit>.
type environment struct{ Stack, Repo, Branch, Host string }

// environments lists the branches the unit's apps deploy from. Stacks
// without a source (only main) and files that do not parse are left out:
// the deployer says what is wrong with them.
func (g *Git) environments(ctx context.Context, ns string) ([]environment, error) {
	f := configFiles{g: g, ns: ns, ref: "main"}
	entries, err := f.List(ctx, stack.Dir)
	if errors.Is(err, agents.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []environment
	for _, e := range entries {
		name, ok := strings.CutSuffix(e.Name, ".yaml")
		if e.Type != "file" || !ok {
			continue
		}
		data, err := f.Read(ctx, stack.Dir+"/"+e.Name)
		if err != nil {
			return nil, err
		}
		s, err := stack.ParseIn([]byte(data), ns, name)
		if err != nil || s.Source == "" {
			continue
		}
		for _, b := range s.Branches() {
			out = append(out, environment{Stack: name, Repo: s.Source, Branch: b, Host: s.Hostname(b)})
		}
	}
	return out, nil
}

// CreateBranch makes the branch name of org/repo from the tip of from, as
// the person: the repo's rules decide whether they may. It answers with
// the branch's page.
func (g *Git) CreateBranch(ctx context.Context, as, org, repo, name, from string) (string, error) {
	if err := validOrg(org); err != nil {
		return "", err
	}
	if err := validRepo(repo); err != nil {
		return "", err
	}
	if !branchName.MatchString(name) || strings.Contains(name, "..") || strings.HasPrefix(name, "-") || strings.HasSuffix(name, "/") || strings.HasSuffix(name, ".lock") {
		return "", fmt.Errorf("%w: branch name %q", ErrInvalid, name)
	}
	if strings.HasPrefix(name, ChangeBranch) {
		return "", fmt.Errorf("%w: %s branches are made by propose_patch", ErrInvalid, ChangeBranch)
	}
	if from == "" {
		from = "main"
	}
	git := g.as(as)
	_, err := git.MakeBranch(ctx, org, repo, name, from)
	switch {
	case errors.Is(err, gitserver.ErrExists):
		return "", refused{fmt.Sprintf("%s/%s already has a branch %s", org, repo, name)}
	case notFound(err):
		return "", refused{fmt.Sprintf("%s/%s has no branch %s to start from, or %s cannot see the repo", org, repo, from, as)}
	case errors.Is(err, gitserver.ErrForbidden):
		return "", refused{fmt.Sprintf("%s may not make branches in %s/%s", as, org, repo)}
	case err != nil:
		return "", err
	}
	r, err := git.Repo(ctx, org, repo)
	if err != nil {
		return "", nil
	}
	return r.URL + "/src/branch/" + escapePath(name), nil
}

// builtinReserved is the platform's own name, for when
// garrison/platform's reserved-hostnames.yaml cannot be read.
var builtinReserved = []string{PlatformUnit}

// reservedHostnames are the names under the domain that the platform keeps
// for itself (garrison/platform's reserved-hostnames.yaml): a unit's apps
// live at <unit>.<domain>, so no unit may be named so.
func (g *Git) reservedHostnames(ctx context.Context) []string {
	raw, err := g.File(ctx, PlatformUnit, "platform", "reserved-hostnames.yaml")
	if err != nil {
		return builtinReserved
	}
	var f struct {
		Reserved []string `yaml:"reserved"`
	}
	if yaml.Unmarshal([]byte(raw), &f) != nil || len(f.Reserved) == 0 {
		return builtinReserved
	}
	return append(f.Reserved, builtinReserved...)
}

// Tokens lists person's own tokens for git over HTTPS, without their
// secrets, which are shown once only.
func (g *Git) Tokens(ctx context.Context, person string) ([]gitserver.Token, error) {
	if !userName.MatchString(person) {
		return nil, fmt.Errorf("%w: user %q", ErrInvalid, person)
	}
	return g.as(person).Tokens(ctx, person)
}

// MakeToken makes person a token named name, as them: the Git server
// lets an account make only its own. Its secret is in the answer only.
func (g *Git) MakeToken(ctx context.Context, person string, in gitserver.TokenIn) (*gitserver.TokenOut, error) {
	if !userName.MatchString(person) {
		return nil, fmt.Errorf("%w: user %q", ErrInvalid, person)
	}
	return g.as(person).MakeTokenIn(ctx, person, in)
}

// Writable lists the repos person may write to, as <unit>/<repo>, which a
// limited token may be for.
func (g *Git) Writable(ctx context.Context, person string) ([]string, error) {
	c := g.as(person)
	units, err := c.Units(ctx)
	if err != nil {
		return nil, err
	}
	out := []string{}
	for _, u := range units {
		repos, err := c.Repos(ctx, u.Name)
		if err != nil {
			return nil, err
		}
		for _, r := range repos {
			if r.Level >= gitserver.Write && !r.Archived {
				out = append(out, r.Full())
			}
		}
	}
	slices.Sort(out)
	return out, nil
}

// DeleteToken deletes person's token id, as them.
func (g *Git) DeleteToken(ctx context.Context, person string, id int64) error {
	if !userName.MatchString(person) {
		return fmt.Errorf("%w: user %q", ErrInvalid, person)
	}
	return g.as(person).DeleteToken(ctx, person, id)
}

// ChangeBuilds are the builds of change n's head commit, as person sees
// them: newest first.
func (g *Git) ChangeBuilds(ctx context.Context, person, ns, repo string, n int) ([]gitserver.Build, error) {
	c := g.as(person)
	ch, err := c.Change(ctx, ns, repo, int64(n))
	if err != nil {
		return nil, err
	}
	all, err := c.Builds(ctx, ns, repo)
	if err != nil {
		return nil, err
	}
	var out []gitserver.Build
	for _, b := range all {
		if ch.HeadSHA != "" && b.SHA == ch.HeadSHA {
			out = append(out, b)
		}
	}
	return out, nil
}

// BuildStream follows build id of ns/repo as it runs, as person may read
// it, from the log's byte from: the Git server's Server-Sent Events.
func (g *Git) BuildStream(ctx context.Context, person, ns, repo string, id, from int64) (io.ReadCloser, error) {
	c := g.as(person)
	b, err := c.Build(ctx, id)
	if err != nil {
		return nil, err
	}
	if !strings.EqualFold(b.Unit, ns) || !strings.EqualFold(b.Name, repo) {
		return nil, fmt.Errorf("build %d of %s/%s: %w", id, ns, repo, gitserver.ErrNotFound)
	}
	return c.BuildStream(ctx, id, from)
}

// BuildWithLog is build id of ns/repo with its log, as person may read
// it; a build of another repo is not there.
func (g *Git) BuildWithLog(ctx context.Context, person, ns, repo string, id int64) (*gitserver.Build, string, error) {
	c := g.as(person)
	b, err := c.Build(ctx, id)
	if err != nil {
		return nil, "", err
	}
	if !strings.EqualFold(b.Unit, ns) || !strings.EqualFold(b.Name, repo) {
		return nil, "", fmt.Errorf("build %d of %s/%s: %w", id, ns, repo, gitserver.ErrNotFound)
	}
	text, err := c.Log(ctx, id)
	if err != nil {
		return nil, "", err
	}
	return &b.Build, text, nil
}

// BranchBuilds are the builds of a repo's branch, as person sees them:
// newest first.
func (g *Git) BranchBuilds(ctx context.Context, person, ns, repo, branch string) ([]gitserver.Build, error) {
	all, err := g.as(person).Builds(ctx, ns, repo)
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(all, func(b gitserver.Build) bool { return b.Branch != branch }), nil
}
