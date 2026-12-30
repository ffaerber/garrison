package agentapi

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"log"
	"slices"
	"strings"
	"sync"
	"time"

	"garrison/control-plane/internal/agents"
	"garrison/control-plane/internal/events"
	"garrison/control-plane/internal/gitserver"
	"garrison/control-plane/internal/runner"
)

// Images builds an image for each agent whose agent.yaml names packages:
// the sandbox image with them installed, so its turns begin with its tools.
// It is made again when the packages change or the sandbox image does. An
// agent keeps its image until the new one is there, also when that fails.
type Images struct {
	Base   string // the sandbox image, with its tag
	Agents Agents
	Engine runner.Engine
	Store  events.AgentImages
	Events events.Recorder
	Tokens Tokens
	// Registry is where the images are pushed, RegistryCA its certificate,
	// if self-signed.
	Registry, RegistryCA string
	Timeout              time.Duration // of a build; 20 minutes if unset
	Retry                time.Duration // after a failed one; 10 minutes if unset

	mu     sync.Mutex
	builds map[string]*imageBuild // by image
}

type imageBuild struct {
	done  chan struct{}
	err   error
	ended time.Time
}

// Tokens gives the build account a token for one build.
type Tokens interface {
	MakeToken(ctx context.Context, account, name string) (*gitserver.TokenOut, error)
	DeleteToken(ctx context.Context, account string, id int64) error
}

// Name is the image of an agent with packages: the sandbox image's name, its
// tag, and a hash of the packages. Agents with the same share it.
func (m *Images) Name(packages []string) string {
	if len(packages) == 0 {
		return m.Base
	}
	sorted := slices.Sorted(slices.Values(packages))
	sum := sha256.Sum256([]byte(strings.Join(slices.Compact(sorted), " ")))
	return m.Base + "-" + hex.EncodeToString(sum[:])[:10]
}

// For is the image agent runs in now: its own, else the one it had before,
// while its own is built. Without one before, it waits for the build, and
// gets the plain sandbox image if that fails.
func (m *Images) For(ctx context.Context, a agents.Agent) string {
	if m == nil {
		return ""
	}
	if len(a.Packages) == 0 {
		return m.Base
	}
	want := m.Name(a.Packages)
	had, err := m.Store.AgentImage(ctx, a.Name)
	if err != nil {
		log.Printf("agents: the image of %s: %v", a.Name, err)
	}
	if had == want {
		return want
	}
	b := m.start(a, want)
	if had != "" {
		return had
	}
	select {
	case <-b.done:
		if b.err == nil {
			return want
		}
	case <-ctx.Done():
	}
	return m.Base
}

// Now is the image agent has already, for an eval, whose agent may be only
// proposed: nothing is built for it.
func (m *Images) Now(ctx context.Context, a agents.Agent) string {
	if m == nil {
		return ""
	}
	if len(a.Packages) > 0 {
		if had, err := m.Store.AgentImage(ctx, a.Name); err == nil && had != "" {
			return had
		}
	}
	return m.Base
}

// start begins the build of want for a, or finds the one that runs, or
// failed not long ago.
func (m *Images) start(a agents.Agent, want string) *imageBuild {
	retry := m.Retry
	if retry <= 0 {
		retry = 10 * time.Minute
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.builds == nil {
		m.builds = map[string]*imageBuild{}
	}
	if b := m.builds[want]; b != nil && (b.ended.IsZero() || b.err == nil || time.Since(b.ended) < retry) {
		if !b.ended.IsZero() && b.err == nil {
			// Built for another agent with the same packages.
			if err := m.Store.SetAgentImage(context.Background(), a.Name, want); err != nil {
				log.Printf("agents: the image of %s: %v", a.Name, err)
			} else {
				m.built(a, want)
			}
		}
		return b
	}
	b := &imageBuild{done: make(chan struct{})}
	m.builds[want] = b
	go func() {
		defer close(b.done) // once the feed knows, too
		timeout := m.Timeout
		if timeout <= 0 {
			timeout = 20 * time.Minute
		}
		ctx, cancel := context.WithTimeout(context.Background(), timeout)
		defer cancel()
		begun := time.Now()
		out, err := m.build(ctx, a, want)
		if err == nil {
			err = m.Store.SetAgentImage(ctx, a.Name, want)
		}
		m.mu.Lock()
		b.err, b.ended = err, time.Now()
		m.mu.Unlock()
		if err == nil {
			log.Printf("agents: built %s for %s in %s (%s)", want, a.Name, time.Since(begun).Round(time.Second), strings.Join(a.Packages, ", "))
			m.built(a, want)
			return
		}
		log.Printf("agents: the image of %s was not built: %v\n%s", a.Name, err, out)
		if m.Events != nil {
			ev := events.Event{Kind: events.KindPipeline, Status: events.StatusFailed, Unit: agents.PlatformUnit, Repo: "config", Agent: a.Name,
				Title:  fmt.Sprintf("the image of the agent %s was not built", a.Name),
				Detail: fmt.Sprintf("Its packages (%s) could not be installed: %v. It keeps the image it had, or the plain one. Tried again in %s.\n\n%s", strings.Join(a.Packages, ", "), err, retry, out),
				Key:    events.AgentImage + a.Name + ":" + want}
			m.Events.Record(context.Background(), ev)
		}
	}()
	return b
}

// built tells the feed that a's image is there, which ends a failure before
// it in people's inboxes.
func (m *Images) built(a agents.Agent, want string) {
	if m.Events == nil {
		return
	}
	m.Events.Record(context.Background(), events.Event{Kind: events.KindPipeline, Status: events.StatusOK, Unit: agents.PlatformUnit, Repo: "config", Agent: a.Name,
		Title:  fmt.Sprintf("the image of the agent %s is built", a.Name),
		Detail: fmt.Sprintf("With its packages: %s.", strings.Join(a.Packages, ", ")),
		Key:    events.AgentImage + a.Name + ":" + want})
}

// imageScript builds the image with BuildKit, as the repos' builds do: the
// registry by the step's gateway, the certificate, the account's token.
const imageScript = `echo "$(ip route | awk '/default/ { print $3 }') $REGISTRY" >> /etc/hosts
[ -z "$REGISTRY_CA" ] || printf '%s\n' "$REGISTRY_CA" >> /etc/ssl/certs/ca-certificates.crt
mkdir -p "$HOME/.docker" image
printf '{"auths":{"%s":{"auth":"%s"}}}' "$REGISTRY" "$(printf '%s:%s' "$REGISTRY_USER" "$REGISTRY_TOKEN" | base64 | tr -d '\n')" > "$HOME/.docker/config.json"
printf 'FROM %s\nUSER root\nRUN apk add --no-cache %s\nUSER node\n' "$BASE" "$PACKAGES" > image/Dockerfile
# Up to five minutes for BuildKit: the cluster's NetworkPolicies let a new
# pod through only some seconds after it starts, and refuse it before; and
# after a restart of the machine this is often there first.
for i in $(seq 60); do buildctl --addr tcp://garrison-buildkit:1234 debug workers >/dev/null 2>&1 && break; sleep 5; done
buildctl --addr tcp://garrison-buildkit:1234 build --progress plain --frontend dockerfile.v0 \
  --local context=image --local dockerfile=image --output "type=image,name=$IMAGE,push=true" 2>&1
`

// buildImage is the image of the build's one step, as the repos' build
// files have it.
const buildImage = "moby/buildkit:v0.35.2"

// build builds want, and returns the end of what the build said.
func (m *Images) build(ctx context.Context, a agents.Agent, want string) (string, error) {
	account := gitserver.BuilderName(agents.PlatformUnit)
	tok, err := m.Tokens.MakeToken(ctx, account, "image of "+a.Name)
	if err != nil {
		return "", fmt.Errorf("no token for %s: %w", account, err)
	}
	defer m.Tokens.DeleteToken(context.WithoutCancel(ctx), account, tok.ID)
	job := runner.Job{
		Name:   "garrison-image-" + want[strings.LastIndex(want, "-")+1:],
		Labels: map[string]string{"garrison.build": "image", "garrison.unit": agents.PlatformUnit},
		Steps: []runner.JobStep{{Image: buildImage, Script: imageScript, Env: map[string]string{
			"BASE": m.Base, "IMAGE": want, "PACKAGES": strings.Join(a.Packages, " "),
			"REGISTRY": m.Registry, "REGISTRY_CA": m.RegistryCA, "REGISTRY_USER": account, "REGISTRY_TOKEN": tok.Secret,
		}}},
	}
	defer m.Engine.Remove(context.WithoutCancel(ctx), job.Name)
	if err := m.Engine.Start(ctx, job); err != nil {
		return "", err
	}
	var out bytes.Buffer
	err = m.Engine.Step(ctx, job.Name, 0, &out)
	said := out.String()
	if len(said) > 2000 {
		said = "…" + said[len(said)-2000:]
	}
	return strings.ToValidUTF8(said, "?"), err
}

// Run builds what is missing, looking every minute until ctx ends, so an
// agent's image is there before its next turn.
func (m *Images) Run(ctx context.Context) {
	tick := time.NewTicker(time.Minute)
	defer tick.Stop()
	for {
		m.look(ctx)
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

func (m *Images) look(ctx context.Context) {
	all, err := m.Agents.All(ctx)
	if err != nil {
		log.Printf("agents: images: %v", err)
		return
	}
	seen := map[string]bool{}
	for _, a := range all {
		// An agent is the same in every unit.
		if seen[a.Name] || len(a.Packages) == 0 {
			continue
		}
		seen[a.Name] = true
		want := m.Name(a.Packages)
		if had, err := m.Store.AgentImage(ctx, a.Name); err != nil || had == want {
			continue
		}
		b := m.start(a, want)
		select { // one build after another
		case <-b.done:
		case <-ctx.Done():
			return
		}
	}
}
