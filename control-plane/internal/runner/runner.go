// Package runner runs the builds of the repos (docs/git.md): on a push
// whose commit has a .garrison/build.yaml for that branch, each of its
// steps runs as a container of its image, one after another, in a work
// folder they share, and the Git server records how it went.
package runner

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"os/exec"
	"path"
	"strings"
	"sync"
	"time"

	"garrison/control-plane/internal/gitserver"

	"gopkg.in/yaml.v3"
)

// File is the path of a repo's build file.
const File = ".garrison/build.yaml"

// BuildFile is what a repo's build file says.
type BuildFile struct {
	On struct {
		Push struct {
			// Branches the build runs for (globs; "**" is any); empty: all.
			Branches []string `yaml:"branches"`
			// PathsIgnore: a push changing only these paths builds nothing.
			PathsIgnore []string `yaml:"paths-ignore"`
		} `yaml:"push"`
	} `yaml:"on"`
	Steps []Step `yaml:"steps"`
}

// Step runs run with sh in a container of image.
type Step struct {
	Name  string            `yaml:"name"`
	Image string            `yaml:"image"`
	Run   string            `yaml:"run"`
	Env   map[string]string `yaml:"env"`
}

// Parse reads a build file.
func Parse(data []byte) (*BuildFile, error) {
	var f BuildFile
	d := yaml.NewDecoder(bytes.NewReader(data))
	d.KnownFields(true)
	if err := d.Decode(&f); err != nil {
		return nil, fmt.Errorf("%s: %w", File, err)
	}
	if len(f.Steps) == 0 {
		return nil, fmt.Errorf("%s: no steps", File)
	}
	for i, s := range f.Steps {
		if s.Image == "" || strings.TrimSpace(s.Run) == "" {
			return nil, fmt.Errorf("%s: step %d needs an image and something to run", File, i+1)
		}
		if strings.HasPrefix(s.Image, "-") {
			return nil, fmt.Errorf("%s: step %d: image %q", File, i+1, s.Image)
		}
	}
	return &f, nil
}

// Glob matches name against pattern, in which * matches within a part of
// a path and ** matches any number of parts.
func Glob(pattern, name string) bool {
	if pattern == "**" {
		return true
	}
	if strings.Contains(pattern, "**") {
		pre, post, _ := strings.Cut(pattern, "**")
		if !strings.HasPrefix(name, pre) {
			return false
		}
		rest := strings.TrimPrefix(name, pre)
		post = strings.TrimPrefix(post, "/")
		if post == "" {
			return true
		}
		parts := strings.Split(rest, "/")
		for i := range parts {
			if Glob(post, strings.Join(parts[i:], "/")) {
				return true
			}
		}
		return false
	}
	ok, _ := path.Match(pattern, name)
	return ok
}

// Wants tells whether a push of branch, changing files, builds.
func (f *BuildFile) Wants(branch string, files []string) bool {
	if bs := f.On.Push.Branches; len(bs) > 0 {
		match := false
		for _, b := range bs {
			match = match || Glob(b, branch)
		}
		if !match {
			return false
		}
	}
	if ign := f.On.Push.PathsIgnore; len(ign) > 0 && len(files) > 0 {
		for _, p := range files {
			ignored := false
			for _, g := range ign {
				ignored = ignored || Glob(g, p)
			}
			if !ignored {
				return true
			}
		}
		return false
	}
	return true
}

// Docker runs the docker command.
type Docker interface {
	Run(ctx context.Context, out io.Writer, args ...string) error
}

// CLI is the docker command, at Host (DOCKER_HOST; "": its default).
type CLI struct{ Host string }

func (c CLI) Run(ctx context.Context, out io.Writer, args ...string) error {
	cmd := exec.CommandContext(ctx, "docker", args...)
	if c.Host != "" {
		cmd.Env = append(cmd.Environ(), "DOCKER_HOST="+c.Host)
	}
	cmd.Stdout, cmd.Stderr = out, out
	cmd.WaitDelay = 10 * time.Second
	return cmd.Run()
}

// Runner takes builds of the units For says.
type Runner struct {
	Git    *gitserver.Client
	Docker Docker
	// For tells whether this runner builds a unit's repos.
	For func(unit string) bool
	// Network the steps' containers join; DNS they look names up with
	// (the cluster's, where the Git server is git.garrison.svc.cluster.local).
	Network, DNS string
	// GitURL is the Git server as the steps reach it.
	GitURL string
	// Registry is where they push images; RegistryCA its certificate, if
	// self-signed.
	Registry, RegistryCA string
	// DockerInSteps gives the steps the machine's Docker (the platform's
	// own builds only).
	DockerInSteps bool
	// Timeout of a whole build.
	Timeout time.Duration
	// Memory limit of each step's container, e.g. "4g"; "": none.
	Memory string

	queue chan gitserver.Event
	once  sync.Once
}

// Run follows the Git server's pushes until ctx ends, building one at a
// time.
func (r *Runner) Run(ctx context.Context) {
	r.once.Do(func() { r.queue = make(chan gitserver.Event, 1000) })
	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case e := <-r.queue:
				r.build(ctx, e)
			}
		}
	}()
	// From every push the Git server still keeps: one made while the
	// runner started, or before, is built too; build skips what was.
	since := int64(-1)
	for ctx.Err() == nil {
		var err error
		since, err = r.Git.Events(ctx, since, func(e gitserver.Event) {
			if e.Kind == gitserver.EvPush && e.After != "" && (r.For == nil || r.For(e.Unit)) {
				r.queue <- e
			}
		})
		if ctx.Err() != nil {
			return
		}
		log.Printf("runner: events: %v; again in 5 s", err)
		select {
		case <-ctx.Done():
		case <-time.After(5 * time.Second):
		}
	}
}

// Push hands the runner one push, as the event stream does.
func (r *Runner) Push(e gitserver.Event) {
	r.once.Do(func() { r.queue = make(chan gitserver.Event, 1000) })
	r.queue <- e
}

// logWriter sends a build's output to the Git server, in pieces.
type logWriter struct {
	ctx context.Context
	git *gitserver.Client
	id  int64
	mu  sync.Mutex
	buf bytes.Buffer
}

func (w *logWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	w.buf.Write(p)
	full := w.buf.Len() > 32<<10
	w.mu.Unlock()
	if full {
		w.Flush()
	}
	return len(p), nil
}

func (w *logWriter) Flush() {
	w.mu.Lock()
	data := append([]byte(nil), w.buf.Bytes()...)
	w.buf.Reset()
	w.mu.Unlock()
	if len(data) > 0 {
		if err := w.git.AppendLog(context.WithoutCancel(w.ctx), w.id, data); err != nil {
			log.Printf("runner: build %d: log: %v", w.id, err)
		}
	}
}

func (w *logWriter) printf(format string, args ...any) { fmt.Fprintf(w, format, args...) }

// build runs the build of one push, if its commit asks for one.
func (r *Runner) build(ctx context.Context, e gitserver.Event) {
	data, err := r.Git.Read(ctx, e.Unit, e.Repo, File, e.After)
	if errors.Is(err, gitserver.ErrNotFound) {
		return
	}
	if err != nil {
		log.Printf("runner: %s/%s %s: %v", e.Unit, e.Repo, short(e.After), err)
		return
	}
	var files []string
	if e.Before != "" {
		if cmp, err := r.Git.Compare(ctx, e.Unit, e.Repo, e.Before, e.After); err == nil {
			for _, f := range cmp.Files {
				files = append(files, f.Path)
			}
		}
	}
	bf, perr := Parse(data)
	if perr == nil && !bf.Wants(e.Branch, files) {
		return
	}
	// Once: a push seen again after the runner started anew is not built
	// again, however many builds came since. One that has not ended was cut
	// off with an earlier run, as this one builds one at a time: it is ended
	// and built anew now, since its push is not seen a third time.
	in := gitserver.BuildIn{SHA: e.After, Branch: e.Branch, Once: true}
	b, err := r.Git.StartBuild(ctx, e.Unit, e.Repo, in)
	if err == nil && b.Existing && b.Finished == nil {
		log.Printf("runner: build %d of %s/%s was cut off by a restart: built anew", b.ID, e.Unit, e.Repo)
		if err := r.Git.EditBuild(ctx, b.ID, gitserver.BuildEdit{State: gitserver.Errored}); err != nil && !errors.Is(err, gitserver.ErrConflict) {
			log.Printf("runner: build %d: %v", b.ID, err)
			return
		}
		in.Once = false
		b, err = r.Git.StartBuild(ctx, e.Unit, e.Repo, in)
	}
	if err != nil {
		log.Printf("runner: %s/%s %s: cannot start a build: %v", e.Unit, e.Repo, short(e.After), err)
		return
	}
	if b.Existing {
		return
	}
	lw := &logWriter{ctx: ctx, git: r.Git, id: b.ID}
	defer lw.Flush()
	if perr != nil {
		lw.printf("%v\n", perr)
		r.Git.EditBuild(ctx, b.ID, gitserver.BuildEdit{State: gitserver.Errored})
		return
	}
	state := r.steps(ctx, b, bf, e, lw)
	lw.Flush()
	if err := r.Git.EditBuild(context.WithoutCancel(ctx), b.ID, gitserver.BuildEdit{State: state, Steps: b.Steps}); err != nil {
		log.Printf("runner: build %d: %v", b.ID, err)
	}
	log.Printf("runner: build %d of %s/%s %s on %s: %s", b.ID, e.Unit, e.Repo, short(e.After), e.Branch, state)
}

func short(sha string) string {
	if len(sha) > 12 {
		return sha[:12]
	}
	return sha
}

// timeout is how long a whole build may take: Timeout, an hour if unset.
func (r *Runner) timeout() time.Duration {
	if r.Timeout <= 0 {
		return time.Hour
	}
	return r.Timeout
}

// steps runs the build's steps, and says how it went.
func (r *Runner) steps(ctx context.Context, b *gitserver.BuildOut, bf *BuildFile, e gitserver.Event, lw *logWriter) string {
	ctx, cancel := context.WithTimeout(ctx, r.timeout())
	defer cancel()
	for _, s := range bf.Steps {
		b.Steps = append(b.Steps, gitserver.BuildStep{Name: s.Name, State: gitserver.Pending})
	}
	r.Git.EditBuild(ctx, b.ID, gitserver.BuildEdit{State: gitserver.Running, Steps: b.Steps})
	vol := fmt.Sprintf("garrison-build-%d", b.ID)
	var out bytes.Buffer
	if err := r.Docker.Run(ctx, &out, "volume", "create", vol); err != nil {
		lw.printf("could not make the work folder: %v\n%s", err, out.String())
		return gitserver.Errored
	}
	defer r.Docker.Run(context.WithoutCancel(ctx), io.Discard, "volume", "rm", "-f", vol)
	env := map[string]string{
		"GARRISON_GIT": r.GitURL, "GARRISON_USER": b.Account, "GARRISON_TOKEN": b.Token,
		"REPO": e.Unit + "/" + e.Repo, "SHA": e.After, "BRANCH": e.Branch,
		"REGISTRY": r.Registry, "REGISTRY_CA": r.RegistryCA,
		"REGISTRY_USER": b.Account, "REGISTRY_TOKEN": b.Token,
	}
	for i, s := range bf.Steps {
		now := time.Now().UTC()
		b.Steps[i].State, b.Steps[i].Started = gitserver.Running, &now
		r.Git.EditBuild(ctx, b.ID, gitserver.BuildEdit{State: gitserver.Running, Steps: b.Steps})
		name := s.Name
		if name == "" {
			name = fmt.Sprintf("step %d", i+1)
		}
		lw.printf("==> %s (%s)\n", name, s.Image)
		args := []string{"run", "--rm", "--name", fmt.Sprintf("%s-%d", vol, i+1),
			"--label", "garrison.build=" + fmt.Sprint(b.ID), "--label", "garrison.unit=" + e.Unit,
			"-v", vol + ":/work", "-w", "/work"}
		if r.Network != "" {
			args = append(args, "--network", r.Network)
		}
		if r.DNS != "" {
			args = append(args, "--dns", r.DNS)
		}
		if r.Memory != "" {
			args = append(args, "--memory", r.Memory)
		}
		if r.DockerInSteps {
			args = append(args, "-v", "/var/run/docker.sock:/var/run/docker.sock")
		}
		for k, v := range env {
			args = append(args, "-e", k+"="+v)
		}
		for k, v := range s.Env {
			args = append(args, "-e", k+"="+v)
		}
		// The step's script, whatever the image's own entrypoint.
		args = append(args, "--entrypoint", "sh", s.Image, "-ec", s.Run)
		err := r.Docker.Run(ctx, lw, args...)
		end := time.Now().UTC()
		b.Steps[i].Finished = &end
		if err != nil {
			b.Steps[i].State = gitserver.Failure
			if ctx.Err() != nil {
				lw.printf("==> stopped: the build took longer than %s\n", r.timeout())
			} else {
				lw.printf("==> %s failed: %v\n", name, err)
			}
			for j := i + 1; j < len(b.Steps); j++ {
				b.Steps[j].State = "skipped"
			}
			return gitserver.Failure
		}
		b.Steps[i].State = gitserver.Success
	}
	return gitserver.Success
}
