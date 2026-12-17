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
	"fmt"
	"garrison/control-plane/internal/gitserver"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"garrison/control-plane/internal/events"
	"gopkg.in/yaml.v3"
)

// Releases (docs/releases.md): the deployer looks for a new version of
// Garrison where garrison/config's releases.yaml says, commits each repo's
// part onto that repo's branch upstream and opens a change from it
// into main, for a root admin to merge.
const (
	ReleasesFile   = "releases.yaml"
	UpstreamBranch = "upstream"
	ReleaseEvery   = 6 * time.Hour
	// ReleaseRetry is how soon a look that failed is tried again: a pod
	// just started may find the Git server refusing it for its first seconds.
	ReleaseRetry = time.Minute
	// ReleaseRepo is the repo whose tags say which release was last taken.
	ReleaseRepo = "control-plane"
	// releaseMax is the largest repos.tar.gz taken, packed and unpacked.
	releaseMax = 256 << 20
)

// release is a release's release.json.
type release struct {
	Version string `json:"version"`
	SHA256  string `json:"sha256"`
}

var versionRe = regexp.MustCompile(`^v(\d+)\.(\d+)\.(\d+)$`)

// newer tells whether version a is later than b; b may be "" (none yet).
// Versions are v<major>.<minor>.<patch>; a that is not one is never newer.
func newer(a, b string) bool {
	ma := versionRe.FindStringSubmatch(a)
	if ma == nil {
		return false
	}
	mb := versionRe.FindStringSubmatch(b)
	if mb == nil {
		return true
	}
	for i := 1; i <= 3; i++ {
		x, _ := strconv.Atoi(ma[i])
		y, _ := strconv.Atoi(mb[i])
		if x != y {
			return x > y
		}
	}
	return false
}

// file is one file of a repo in a release.
type file struct {
	data []byte
	mode os.FileMode
}

// unpack reads repos.tar.gz: each top directory is a repo, by name.
func unpack(gz []byte) (map[string]map[string]file, error) {
	zr, err := gzip.NewReader(bytes.NewReader(gz))
	if err != nil {
		return nil, err
	}
	tr := tar.NewReader(io.LimitReader(zr, releaseMax))
	out := map[string]map[string]file{}
	for {
		h, err := tr.Next()
		if err == io.EOF {
			return out, nil
		}
		if err != nil {
			return nil, err
		}
		name := path.Clean(strings.TrimPrefix(h.Name, "./"))
		if h.Typeflag == tar.TypeDir || name == "." {
			continue
		}
		if h.Typeflag != tar.TypeReg {
			return nil, fmt.Errorf("%s: only files and directories may be in a release", h.Name)
		}
		repo, rel, ok := strings.Cut(name, "/")
		if !ok || !stackName.MatchString(repo) || strings.HasPrefix(name, "/") || slices.Contains(strings.Split(rel, "/"), "..") || slices.Contains(strings.Split(rel, "/"), ".git") {
			return nil, fmt.Errorf("%s: not a file of a repo", h.Name)
		}
		data, err := io.ReadAll(tr)
		if err != nil {
			return nil, err
		}
		if out[repo] == nil {
			out[repo] = map[string]file{}
		}
		out[repo][rel] = file{data, os.FileMode(h.Mode) & 0o755}
	}
}

var imageTag = regexp.MustCompile(`(/garrison/[a-z0-9-]+):([A-Za-z0-9._-]+)`)

// keepTags puts the image tags of garrison's own images in old (a repo's
// kubernetes.yaml on its branch upstream) into new (the release's): a tag
// that repo's build set stays, so merging the release changes no tag.
func keepTags(old, new []byte) []byte {
	tags := map[string]string{}
	for _, m := range imageTag.FindAllSubmatch(old, -1) {
		tags[string(m[1])] = string(m[2])
	}
	return imageTag.ReplaceAllFunc(new, func(b []byte) []byte {
		m := imageTag.FindSubmatch(b)
		if t, ok := tags[string(m[1])]; ok {
			return []byte(string(m[1]) + ":" + t)
		}
		return b
	})
}

// releaseState is what the deployer keeps between looks.
type releaseState struct {
	looked time.Time
	failed string // the last error put in the feed
}

// releasesDue looks for a release when ReleaseEvery has passed since the
// last look, and at start; a look that failed is tried again after
// ReleaseRetry, and the feed is told of the same failure once.
func (c *Config) releasesDue(ctx context.Context, now time.Time) {
	if !c.releases.looked.IsZero() && now.Sub(c.releases.looked) < ReleaseEvery {
		return
	}
	c.releases.looked = now
	if err := c.takeRelease(ctx); err != nil {
		log.Printf("releases: %v", err)
		c.releases.looked = now.Add(ReleaseRetry - ReleaseEvery)
		if err.Error() != c.releases.failed {
			c.releases.failed = err.Error()
			c.record(ctx, events.Event{Kind: events.KindRelease, Status: events.StatusFailed, Repo: ReleaseRepo,
				Title: "A new release of Garrison could not be taken", Detail: err.Error(), Key: "release-failed:" + err.Error()})
		}
		return
	}
	c.releases.failed = ""
}

// releasesFrom reads where releases come from; "" when garrison/config has
// no releases.yaml.
func (c *Config) releasesFrom(ctx context.Context) (string, error) {
	body, err := c.Git.Read(ctx, c.Org, "config", ReleasesFile, "main")
	if errors.Is(err, gitserver.ErrNotFound) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	var f struct {
		From string `yaml:"from"`
	}
	if err := yaml.Unmarshal(body, &f); err != nil {
		return "", fmt.Errorf("%s/config/%s: %w", c.Org, ReleasesFile, err)
	}
	if f.From == "" {
		return "", nil
	}
	u, err := url.Parse(f.From)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
		return "", fmt.Errorf("%s/config/%s: from %q is no web address", c.Org, ReleasesFile, f.From)
	}
	return strings.TrimRight(f.From, "/"), nil
}

// taken is the newest release already taken: the newest version tag of
// garrison/control-plane; "" for none.
func (c *Config) taken(ctx context.Context) (string, error) {
	tags, err := c.Git.Tags(ctx, c.Org, ReleaseRepo)
	if err != nil {
		return "", err
	}
	best := ""
	for _, t := range tags {
		if newer(t.Name, best) {
			best = t.Name
		}
	}
	return best, nil
}

// download reads u from outside, up to releaseMax.
func (c *Config) download(ctx context.Context, u string) ([]byte, error) {
	client := c.Outside
	if client == nil {
		client = &http.Client{Timeout: 10 * time.Minute}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%s: %s", u, resp.Status)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, releaseMax+1))
	if err == nil && len(b) > releaseMax {
		err = fmt.Errorf("%s: larger than %d MiB", u, releaseMax>>20)
	}
	return b, err
}

// takeRelease takes the latest release, if it is newer than the one taken.
func (c *Config) takeRelease(ctx context.Context) error {
	from, err := c.releasesFrom(ctx)
	if err != nil || from == "" {
		return err
	}
	b, err := c.download(ctx, from+"/latest/download/release.json")
	if err != nil {
		return err
	}
	var rel release
	if err := json.Unmarshal(b, &rel); err != nil {
		return fmt.Errorf("release.json: %w", err)
	}
	if !versionRe.MatchString(rel.Version) {
		return fmt.Errorf("release.json: %q is no version like v1.2.3", rel.Version)
	}
	have, err := c.taken(ctx)
	if err != nil || !newer(rel.Version, have) {
		return err
	}
	gz, err := c.download(ctx, from+"/download/"+rel.Version+"/repos.tar.gz")
	if err != nil {
		return err
	}
	sum := sha256.Sum256(gz)
	if !strings.EqualFold(hex.EncodeToString(sum[:]), rel.SHA256) {
		return fmt.Errorf("%s: repos.tar.gz is not the one release.json names (sha256)", rel.Version)
	}
	repos, err := unpack(gz)
	if err != nil {
		return fmt.Errorf("%s: %w", rel.Version, err)
	}
	if _, ok := repos[ReleaseRepo]; !ok {
		return fmt.Errorf("%s: no %s in repos.tar.gz", rel.Version, ReleaseRepo)
	}
	var changed, errs []string
	for _, name := range sortedNames(repos) {
		pr, err := c.releaseRepo(ctx, name, repos[name], rel.Version)
		if err != nil {
			errs = append(errs, fmt.Sprintf("%s: %v", name, err))
			continue
		}
		if pr != "" {
			changed = append(changed, name)
		}
	}
	if len(errs) > 0 {
		return fmt.Errorf("%s: %s", rel.Version, strings.Join(errs, "; "))
	}
	// Taken: the tag says so, also when no repo changed.
	if err := c.Git.MakeTag(ctx, c.Org, ReleaseRepo, rel.Version, UpstreamBranch); err != nil {
		return err
	}
	e := events.Event{Kind: events.KindRelease, Status: events.StatusOK, Repo: ReleaseRepo, Key: "release:" + rel.Version,
		Title: fmt.Sprintf("Garrison %s is out: nothing of this machine changes", rel.Version)}
	if len(changed) > 0 {
		e.Status = events.StatusWaiting
		e.Title = fmt.Sprintf("Garrison %s is out: a root admin merges it into %s", rel.Version, strings.Join(changed, ", "))
		e.Detail = fmt.Sprintf("One change per repo, from its branch %s into main, merged with this machine's own changes.", UpstreamBranch)
	}
	c.record(ctx, e)
	return nil
}

func sortedNames(m map[string]map[string]file) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

// releaseRepo commits a repo's part of release version onto its branch
// upstream and opens the change into main, or moves the open one on.
// It returns the change's address, "" when the repo's upstream
// already held it all and main has it too.
func (c *Config) releaseRepo(ctx context.Context, name string, files map[string]file, version string) (string, error) {
	r, err := c.Git.Repo(ctx, c.Org, name)
	switch {
	case errors.Is(err, gitserver.ErrNotFound):
		// A stack new in this release: a repo whose main holds a README,
		// which the release's change replaces.
		if _, err := c.Git.PutRepo(ctx, c.Org, name, gitserver.RepoIn{}); err != nil {
			return "", err
		}
		fallthrough
	case err == nil && r.Empty:
		if _, err := c.Git.Commit(ctx, c.Org, name, gitserver.CommitIn{Branch: "main", Message: "Start",
			Files: []gitserver.FileChange{{Path: "README.md", Content: []byte("# " + name + "\n")}}}); err != nil {
			return "", err
		}
	case err != nil:
		return "", err
	}
	dir := filepath.Join(c.WorkDir, "releases", name)
	if err := os.RemoveAll(dir); err != nil {
		return "", err
	}
	remote := fmt.Sprintf("%s/%s/%s.git", c.gitURL(), c.Org, name)
	if _, err := c.git(ctx, "clone", "-q", remote, dir); err != nil {
		return "", err
	}
	defer os.RemoveAll(dir)
	// upstream as it is; made from main where it is missing (a machine
	// installed before releases).
	if _, err := c.git(ctx, "-C", dir, "checkout", "-q", UpstreamBranch); err != nil {
		if _, err := c.git(ctx, "-C", dir, "checkout", "-q", "-b", UpstreamBranch, "origin/main"); err != nil {
			return "", err
		}
	}
	old, _ := os.ReadFile(filepath.Join(dir, "kubernetes.yaml"))
	entries, err := os.ReadDir(dir)
	if err != nil {
		return "", err
	}
	for _, e := range entries {
		if e.Name() != ".git" {
			if err := os.RemoveAll(filepath.Join(dir, e.Name())); err != nil {
				return "", err
			}
		}
	}
	for rel, f := range files {
		p := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			return "", err
		}
		data := f.data
		if rel == "kubernetes.yaml" {
			data = keepTags(old, data)
		}
		if err := os.WriteFile(p, data, 0o644|f.mode&0o111); err != nil {
			return "", err
		}
	}
	if _, err := c.git(ctx, "-C", dir, "add", "-A"); err != nil {
		return "", err
	}
	if _, err := c.git(ctx, "-C", dir, "diff", "--cached", "--quiet"); err != nil {
		if _, err := c.git(ctx, "-C", dir, "-c", "user.name=Garrison releases", "-c", "user.email=releases@"+c.Domain,
			"commit", "-q", "-m", "Garrison "+version); err != nil {
			return "", err
		}
	}
	if _, err := c.git(ctx, "-C", dir, "push", "-q", "origin", "HEAD:"+UpstreamBranch); err != nil {
		return "", err
	}
	// Nothing to merge when main already holds upstream.
	if _, err := c.git(ctx, "-C", dir, "merge-base", "--is-ancestor", "HEAD", "origin/main"); err == nil {
		return "", nil
	}
	return c.releasePull(ctx, name, version)
}

// releasePull opens the change from upstream into main, or renames the
// open one, which the push has moved on already.
func (c *Config) releasePull(ctx context.Context, name, version string) (string, error) {
	chs, err := c.Git.Changes(ctx, c.Org, name, gitserver.ChangeQuery{Head: UpstreamBranch, Base: "main"})
	if err != nil {
		return "", err
	}
	title := "Garrison " + version
	text := fmt.Sprintf("Garrison %s, as released, merged with this machine's own changes. Where both changed the same lines, resolve the conflict here. Merged, the deployer deploys it. See docs/releases.md.", version)
	for _, ch := range chs {
		_, err := c.Git.EditChange(ctx, c.Org, name, ch.Number, gitserver.ChangeEdit{Title: &title, Body: &text})
		return ch.URL, err
	}
	ch, err := c.Git.OpenChange(ctx, c.Org, name, gitserver.ChangeIn{Head: UpstreamBranch, Base: "main", Title: title, Body: text})
	if err != nil {
		return "", err
	}
	return ch.URL, nil
}
