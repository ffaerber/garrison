// Package stack parses and validates the platform's stack format.
package stack

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/santhosh-tekuri/jsonschema/v6"
	"gopkg.in/yaml.v3"

	"garrison/schemas"
)

// MainEnvironment is the environment whose hostname is the stack name.
const MainEnvironment = "main"

// PreviewEnvironment, if a stack has it, is no branch: each open pull
// request of the repo is deployed like it, as the environment pr-<number>
// at pr-<number>-<stack>.<domain>, and taken down when the pull request
// closes.
const PreviewEnvironment = "preview"

var previewName = regexp.MustCompile(`^pr-[0-9]+$`)

// PreviewName is the environment of pull request n.
func PreviewName(n int) string { return fmt.Sprintf("pr-%d", n) }

// IsPreview tells whether an environment is a pull request's preview.
func IsPreview(env string) bool { return previewName.MatchString(env) }

// Branches are the environments deployed from a branch of their name.
func (s *Stack) Branches() []string {
	return slices.DeleteFunc(s.EnvironmentNames(), func(e string) bool { return e == PreviewEnvironment })
}

// WithPreviews makes the environments of the previews names (pr-<n>) like
// the preview environment, and drops it, as it is deployed only through
// them. It does nothing to a stack without previews.
func (s *Stack) WithPreviews(names []string) {
	p, ok := s.Environments[PreviewEnvironment]
	if !ok {
		return
	}
	delete(s.Environments, PreviewEnvironment)
	for _, n := range names {
		e := p
		e.Hostname = s.Hostname(n)
		s.Environments[n] = e
	}
}

// Placeholders in a service's image: {{registry}} is the installation's
// registry, {{commit}} the environment's commit. Spaces inside the braces
// are allowed, as they are commonly written.
var (
	RegistryPlaceholder = regexp.MustCompile(`\{\{\s*registry\s*\}\}`)
	CommitPlaceholder   = regexp.MustCompile(`\{\{\s*commit\s*\}\}`)
	// RepoCommitPlaceholder is {{commit:<repo>}}: the commit of another
	// repo of the unit, on the environment's branch where it has one, else
	// on main; a front end and a back end in repos of their own deploy
	// together.
	RepoCommitPlaceholder = regexp.MustCompile(`\{\{\s*commit:([a-z0-9][a-z0-9._-]*)\s*\}\}`)
)

// CommitRepos are the repos whose commits the stack's images name with
// {{commit:<repo>}}, sorted, each once.
func (s *Stack) CommitRepos() []string {
	var out []string
	for _, svc := range s.Services {
		for _, m := range RepoCommitPlaceholder.FindAllStringSubmatch(svc.Image, -1) {
			if !slices.Contains(out, m[1]) {
				out = append(out, m[1])
			}
		}
	}
	slices.Sort(out)
	return out
}

// schemaURL only names the embedded schema in error messages.
const schemaURL = "garrison:///schemas/stack.schema.json"

// maxLabel is the longest DNS label; every hostname is one label.
const maxLabel = 63

type Stack struct {
	Name         string                 `yaml:"stack"`
	Unit         string                 `yaml:"unit"`
	Source       string                 `yaml:"source,omitempty"` // the repo whose branches are its environments
	Entrypoint   string                 `yaml:"entrypoint"`
	Services     map[string]Service     `yaml:"services"`
	Jobs         map[string]Job         `yaml:"jobs"`
	Environments map[string]Environment `yaml:"environments"`
}

type Service struct {
	Image string `yaml:"image"`
	// Command replaces the image's CMD: one image, several roles (api,
	// worker).
	Command []string `yaml:"command"`
	// Replicas is how many copies run; 0 means 1.
	Replicas int `yaml:"replicas"`
	// Health is a path on Port that answers 2xx while the service can take
	// requests.
	Health    string            `yaml:"health"`
	VM        *VM               `yaml:"vm"`
	Port      int               `yaml:"port"`
	Public    string            `yaml:"public"`
	Devices   []string          `yaml:"devices"`
	Resources Resources         `yaml:"resources"`
	Volumes   map[string]Volume `yaml:"volumes"`
	Secrets   []string          `yaml:"secrets"`
	Env       map[string]string `yaml:"env"`
}

type Resources struct {
	Memory string `yaml:"memory"`
}

// VM is a virtual machine in place of a container (KubeVirt). Its service's
// volumes are its disks, datasets of the stack like a container's; Disk
// boots, filled once from the image at From.
type VM struct {
	From     string `yaml:"from"`
	Disk     string `yaml:"disk"`
	CPUs     int    `yaml:"cpus"`
	UserData string `yaml:"userData"`
}

// HasVMs says whether a service of the stack is a VM.
func (s *Stack) HasVMs() bool {
	for _, svc := range s.Services {
		if svc.VM != nil {
			return true
		}
	}
	return false
}

// VMMemory is a VM's memory when its service sets none.
const VMMemory = "1Gi"

// Cores is how many CPUs the VM gets: 1 unless set.
func (v *VM) Cores() int { return max(v.CPUs, 1) }

// Volume is either a dataset (Dataset and Size set) or a share (Share set).
type Volume struct {
	Dataset  string `yaml:"dataset"`
	Size     string `yaml:"size"`
	Pool     string `yaml:"pool"`  // the pool to make it on, by name
	Class    string `yaml:"class"` // or by kind of disk: nvme, ssd, hdd
	Share    string `yaml:"share"`
	Readonly bool   `yaml:"readonly"`
	Path     string `yaml:"path"`
}

// ShareOf is the unit that owns the share a volume mounts, and its name
// there: the stack's own unit's, or another unit's, named <unit>/<share>,
// which that unit publishes to this one (publishes.yaml there).
func (v Volume) ShareOf(unit string) (owner, name string) {
	return SplitShare(unit, v.Share)
}

// SplitShare is ShareOf for a share as a stack names it.
func SplitShare(unit, share string) (owner, name string) {
	if o, n, ok := strings.Cut(share, "/"); ok {
		return o, n
	}
	return unit, share
}

// MountPath is where the volume appears in the container.
func (v Volume) MountPath(name string) string {
	if v.Path != "" {
		return v.Path
	}
	return "/" + name
}

type Environment struct {
	Hostname string `yaml:"hostname"`
	// Private puts the environment behind Garrison's sign-in, for everyone
	// with an account there, or with ForUnit for the unit's people alone.
	Private Private `yaml:"private"`
	// Signin public puts the environment behind the realm public's sign-in,
	// where anyone may sign up (docs/public.md), in place of Garrison's
	// people's (Private).
	Signin string `yaml:"signin,omitempty"`
}

// Private is who of Garrison's people may open an environment: true in the
// file, everyone with an account; unit, the unit's people and root admins.
type Private string

const (
	ForNobody Private = ""     // not private: the sign-in is not asked
	ForPeople Private = "true" // everyone with an account
	ForUnit   Private = "unit"
)

// UnmarshalYAML reads true, false or unit.
func (p *Private) UnmarshalYAML(unmarshal func(any) error) error {
	var v any
	if err := unmarshal(&v); err != nil {
		return err
	}
	switch v {
	case true:
		*p = ForPeople
	case false, nil:
		*p = ForNobody
	case string(ForUnit):
		*p = ForUnit
	default:
		return fmt.Errorf("private is true (everyone with an account), or unit (the unit's people), not %v", v)
	}
	return nil
}

// SigninPublic is Signin for the realm public, where anyone may sign up.
const SigninPublic = "public"

// SignedIn tells whether the environment is behind a sign-in, Garrison's
// (Private) or the public realm's.
func (e Environment) SignedIn() bool { return e.Private != ForNobody || e.Signin == SigninPublic }

var compiled = sync.OnceValue(func() *jsonschema.Schema {
	doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(schemas.Stack))
	if err != nil {
		panic(err)
	}
	c := jsonschema.NewCompiler()
	if err := c.AddResource(schemaURL, doc); err != nil {
		panic(err)
	}
	return c.MustCompile(schemaURL)
})

// Dir is where a unit's stacks are in its config repo: one file each,
// stacks/<name>.yaml.
const Dir = "stacks"

// Parse validates a stack file that stands alone, e.g. one the host's CLI
// deploys: it names its stack and unit.
func Parse(data []byte) (*Stack, error) {
	s, err := parse(data)
	if err != nil {
		return nil, err
	}
	if s.Name == "" || s.Unit == "" {
		return nil, errors.New("a stack file on its own names its stack and unit (stack:, unit:)")
	}
	return s, nil
}

var fileName = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,38}[a-z0-9])?$`)

// OwnName is a stack's name in its unit, as a file of the unit's config
// names it: todo, also when written as its address below the domain,
// todo.<unit>, as list_stacks shows it.
func OwnName(name string) string {
	own, _, _ := strings.Cut(name, ".")
	return own
}

// WebApp is the name of the app that is the page of its unit: its main
// environment answers at the unit's own name too (Short).
const WebApp = "web"

// PartName refuses the unit's own name for an app or a repo of it: the
// unit is what people talk about, and what is in it is named for the part
// it holds.
func PartName(unit, name string) error {
	if unit != "" && name == unit {
		return fmt.Errorf("%s is the unit's own name; name the part it is: web for the page people see (it answers at the unit's own address too), api for a back end, or a plain word for what it is", name)
	}
	return nil
}

// ParseIn validates the stack stacks/<name>.yaml of a unit's config
// repo, whose place names its stack and unit. Without a source repo,
// it has only main, and no image of its own build.
func ParseIn(data []byte, unit, name string) (*Stack, error) {
	if !fileName.MatchString(name) {
		return nil, fmt.Errorf("%s/%s.yaml: the name must be lowercase letters, digits and dashes, at most 40, as it is a hostname", Dir, name)
	}
	if err := PartName(unit, name); err != nil {
		return nil, fmt.Errorf("%s/%s.yaml: %w", Dir, name, err)
	}
	var raw map[string]any
	if err := yaml.Unmarshal(data, &raw); err != nil {
		return nil, fmt.Errorf("parse yaml: %w", err)
	}
	if raw == nil {
		raw = map[string]any{}
	}
	for key, want := range map[string]string{"stack": name, "unit": unit} {
		if v, ok := raw[key]; ok && v != want {
			return nil, fmt.Errorf("%s: %v, but the file is %s/%s.yaml of %s; leave it out", key, v, Dir, name, unit)
		}
		raw[key] = want
	}
	full, err := yaml.Marshal(raw)
	if err != nil {
		return nil, err
	}
	s, err := parse(full)
	if err != nil {
		return nil, err
	}
	if s.Source == "" {
		var errs []error
		for _, env := range s.EnvironmentNames() {
			if env != MainEnvironment {
				errs = append(errs, fmt.Errorf("environment %s needs a source repo, whose branches and pull requests it follows; without one there is only main", env))
			}
		}
		for _, svc := range s.ServiceNames() {
			if img := s.Services[svc].Image; CommitPlaceholder.MatchString(img) {
				errs = append(errs, fmt.Errorf("service %s: {{commit}} in its image needs a source repo, whose commits it names", svc))
			}
		}
		if err := errors.Join(errs...); err != nil {
			return nil, err
		}
	}
	return s, nil
}

// noPaths refuses the key path of a service, which routed a part of the
// page's address to it, and says what to write instead.
func noPaths(raw any) error {
	top, _ := raw.(map[string]any)
	services, _ := top["services"].(map[string]any)
	var errs []error
	for _, name := range sortedKeys(services) {
		if svc, _ := services[name].(map[string]any); svc["path"] != nil {
			errs = append(errs, fmt.Errorf("service %q: there are no paths to services; write public: %s in place of path: %v, which gives it an address of its own, %s.<unit>.<domain>", name, name, svc["path"], name))
		}
	}
	return errors.Join(errs...)
}

// parse validates a stack file against the JSON Schema and the rules the
// schema cannot express, and fills in default hostnames.
func parse(data []byte) (*Stack, error) {
	var raw any
	if err := yaml.Unmarshal(data, &raw); err != nil {
		return nil, fmt.Errorf("parse yaml: %w", err)
	}
	if err := noPaths(raw); err != nil {
		return nil, err
	}
	j, err := json.Marshal(raw)
	if err != nil {
		return nil, fmt.Errorf("parse yaml: %w", err)
	}
	inst, err := jsonschema.UnmarshalJSON(bytes.NewReader(j))
	if err != nil {
		return nil, fmt.Errorf("parse yaml: %w", err)
	}
	if err := compiled().Validate(inst); err != nil {
		return nil, fmt.Errorf("schema: %w", err)
	}

	var s Stack
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(&s); err != nil {
		return nil, fmt.Errorf("parse yaml: %w", err)
	}
	if err := s.check(); err != nil {
		return nil, err
	}
	for name, env := range s.Environments {
		env.Hostname = s.Hostname(name)
		s.Environments[name] = env
	}
	return &s, nil
}

// WithoutHealth are the services that run code of the unit's own, on a port,
// and name no health path: whether such an app works, only the app can say.
// It is asked of what agents propose, not of every stack, so an app from
// before goes on.
func (s *Stack) WithoutHealth() []string {
	var out []string
	for _, name := range s.ServiceNames() {
		svc := s.Services[name]
		if svc.Port != 0 && svc.Health == "" && (CommitPlaceholder.MatchString(svc.Image) || RepoCommitPlaceholder.MatchString(svc.Image)) {
			out = append(out, name)
		}
	}
	return out
}

// The official Postgres image, or one made from it under its name, does not
// start on empty data without one of these. An app's own names for them
// (DATABASE_PASSWORD_FILE) are easily put on the database too.
var (
	postgresImage     = regexp.MustCompile(`(^|/)postgres(:|@|$)`)
	postgresPasswords = []string{"POSTGRES_PASSWORD_FILE", "POSTGRES_PASSWORD", "POSTGRES_HOST_AUTH_METHOD"}
)

func (s *Stack) check() error {
	var errs []error
	fail := func(format string, a ...any) { errs = append(errs, fmt.Errorf(format, a...)) }

	if ep, ok := s.Services[s.Entrypoint]; !ok {
		fail("entrypoint %q is not a service", s.Entrypoint)
	} else {
		if ep.Port == 0 {
			fail("entrypoint service %q needs a port", s.Entrypoint)
		}
		if ep.Public != "" {
			fail("entrypoint service %q already gets the hostname and cannot set public", s.Entrypoint)
		}
	}

	publics := map[string]string{}
	for _, name := range s.ServiceNames() {
		svc := s.Services[name]
		if svc.Public != "" {
			if svc.Port == 0 {
				fail("service %q is public and needs a port", name)
			}
			if other, dup := publics[svc.Public]; dup {
				fail("services %q and %q both use public name %q", other, name, svc.Public)
			}
			publics[svc.Public] = name
			if svc.Public == s.Unit || svc.Public == s.Name {
				fail("service %q: public: %s is the name of its %s already; name the part it is, e.g. api", name, svc.Public, map[bool]string{true: "unit", false: "stack"}[svc.Public == s.Unit])
			}
		}
		if svc.Health != "" && svc.Port == 0 {
			fail("service %q has a health path and needs a port to ask it on", name)
		}
		if svc.Replicas > 1 && svc.ownVolumes() {
			fail("service %q runs %d copies, but a volume of the stack's own is held by one copy at a time", name, svc.Replicas)
		}
		if svc.VM != nil {
			s.checkVM(name, svc, fail)
		}
		if postgresImage.MatchString(svc.Image) && !slices.ContainsFunc(postgresPasswords, func(k string) bool { return svc.Env[k] != "" }) {
			fail("service %q runs Postgres, which ends at once unless its env sets the password: POSTGRES_PASSWORD_FILE: /run/secrets/<secret>, with that secret in its secrets", name)
		}
		paths := map[string]string{}
		for _, vol := range sortedKeys(svc.Volumes) {
			p := svc.Volumes[vol].MountPath(vol)
			if other, dup := paths[p]; dup {
				fail("service %q mounts volumes %q and %q at the same path %s", name, other, vol, p)
			}
			paths[p] = vol
		}
	}

	for _, name := range slices.Sorted(maps.Keys(s.Jobs)) {
		if err := s.CheckJob(s.Jobs[name]); err != nil {
			fail("job %q: %v", name, err)
		}
	}

	seen := map[string]string{}
	for _, env := range s.EnvironmentNames() {
		if previewName.MatchString(env) {
			fail("environment %q: pr-<number> are the previews of pull requests; name the branch otherwise", env)
		}
		if e := s.Environments[env]; e.Private != ForNobody && e.Signin == SigninPublic {
			fail("environment %q: private is for Garrison's people, signin: public for anyone who signs up; not both", env)
		}
		want := s.Hostname(env)
		if got := s.Environments[env].Hostname; got != "" && got != want {
			fail("environment %q must have hostname %q, not %q", env, want, got)
		}
		for _, h := range s.hostnames(env) {
			if label, _, _ := strings.Cut(h, "."); len(label) > maxLabel {
				fail("hostname %q: %q is longer than %d characters", h, label, maxLabel)
			}
			if other, dup := seen[h]; dup {
				fail("hostname %q is used by both environment %q and environment %q", h, other, env)
			}
			seen[h] = env
		}
	}
	return errors.Join(errs...)
}

// checkVM checks a VM's service: its volumes are its disks, datasets of its
// own, and it boots from one of them; what only a container takes, env,
// secrets and devices, it does not.
func (s *Stack) checkVM(name string, svc Service, fail func(string, ...any)) {
	if len(svc.Env) > 0 || len(svc.Secrets) > 0 || len(svc.Devices) > 0 {
		fail("service %q is a VM: it takes no env, secrets or devices (its settings go in vm.userData)", name)
	}
	if svc.Command != nil || svc.Replicas > 1 || svc.Health != "" {
		fail("service %q is a VM: it takes no command, replicas or health", name)
	}
	if _, ok := svc.Volumes[svc.VM.Disk]; !ok {
		fail("service %q boots from volume %q, which it does not have", name, svc.VM.Disk)
	}
	for _, vol := range sortedKeys(svc.Volumes) {
		v := svc.Volumes[vol]
		if v.Share != "" || v.Path != "" {
			fail("service %q is a VM: its volume %q is a disk, a dataset without a path", name, vol)
			continue
		}
		for _, other := range s.ServiceNames() {
			for ov, o := range s.Services[other].Volumes {
				if other != name && o.Dataset == v.Dataset {
					fail("dataset %q is a disk of the VM %q and cannot be mounted by %q too (as %q)", v.Dataset, name, other, ov)
				}
			}
		}
	}
}

// Job is a script the deployer runs in a container of an environment, as
// a Kubernetes Job: a stack's at every deploy (When), or once, as a step of
// a migration (Run).
type Job struct {
	// Service lends it its image, env, secrets and volumes; or Image alone.
	Service string            `yaml:"service"`
	Image   string            `yaml:"image"`
	Command []string          `yaml:"command"` // in place of ENTRYPOINT and CMD
	Env     map[string]string `yaml:"env"`
	Secrets []string          `yaml:"secrets"`
	Timeout string            `yaml:"timeout"` // e.g. 10m; DefaultJobTimeout if empty
	// When is a stack's job's moment: JobBefore (also if empty) or
	// JobAfter.
	When string `yaml:"when"`
}

// When a stack's job runs at a deploy: before the new version rolls out,
// or once it is ready.
const (
	JobBefore = "before"
	JobAfter  = "after"
)

// DefaultJobTimeout and MaxJobTimeout bound how long a job may take.
const (
	DefaultJobTimeout = 10 * time.Minute
	MaxJobTimeout     = 6 * time.Hour
)

// After says whether the job runs once the new version is ready.
func (j Job) After() bool { return j.When == JobAfter }

// Deadline is how long the job may take.
func (j Job) Deadline() time.Duration {
	d, err := time.ParseDuration(j.Timeout)
	if err != nil || d <= 0 {
		return DefaultJobTimeout
	}
	return d
}

// CheckJob checks a job against the stack: the service it names is one of
// its containers, it has a command, its timeout is within bounds.
func (s *Stack) CheckJob(j Job) error {
	var errs []error
	switch {
	case (j.Service == "") == (j.Image == ""):
		errs = append(errs, errors.New("names one of service and image"))
	case j.Service != "":
		if svc, ok := s.Services[j.Service]; !ok {
			errs = append(errs, fmt.Errorf("there is no service %q", j.Service))
		} else if svc.VM != nil {
			errs = append(errs, fmt.Errorf("service %q is a VM, which runs no jobs", j.Service))
		}
	}
	if len(j.Command) == 0 {
		errs = append(errs, errors.New("needs a command"))
	}
	if j.When != "" && j.When != JobBefore && j.When != JobAfter {
		errs = append(errs, fmt.Errorf("when is before or after, not %q", j.When))
	}
	if j.Timeout != "" {
		if d, err := time.ParseDuration(j.Timeout); err != nil || d <= 0 || d > MaxJobTimeout {
			errs = append(errs, fmt.Errorf("timeout %q: a duration up to %s", j.Timeout, MaxJobTimeout))
		}
	}
	return errors.Join(errs...)
}

// JobNames are the stack's jobs that run before (after false) or after the
// rollout, by name.
func (s *Stack) JobNames(after bool) []string {
	var out []string
	for _, name := range slices.Sorted(maps.Keys(s.Jobs)) {
		if s.Jobs[name].After() == after {
			out = append(out, name)
		}
	}
	return out
}

// ownVolumes says whether the service mounts a dataset of the stack's own,
// as opposed to only shares.
func (svc Service) ownVolumes() bool {
	for _, v := range svc.Volumes {
		if v.Share == "" {
			return true
		}
	}
	return false
}

// Label is an environment's own part of its address: the stack name on
// main, <environment>-<stack> elsewhere (dev-todo, pr-12-todo).
func (s *Stack) Label(env string) string {
	if env == MainEnvironment {
		return s.Name
	}
	return env + "-" + s.Name
}

// Hostname is the address of an environment's entry point below the
// installation's domain: <label>.<unit>, e.g. filebrowser.animalfacts, so
// that the unit is in every app's address, and a domain of the unit's own
// can later take its place. It names the environment everywhere else too:
// its stack label, its volumes, its hostname claims.
func (s *Stack) Hostname(env string) string {
	if s.Unit == "" {
		return s.Label(env)
	}
	return s.Label(env) + "." + s.Unit
}

// ServiceHostname is the hostname a service is reachable on in an
// environment, or "" if the service is internal: the entry point's, or
// for another public one its own name's, api.<unit> on main and
// dev-api.<unit> elsewhere, whatever the stack's name.
func (s *Stack) ServiceHostname(env, service string) string {
	switch svc := s.Services[service]; {
	case service == s.Entrypoint:
		return s.Hostname(env)
	case svc.Public != "":
		part := Stack{Name: svc.Public, Unit: s.Unit}
		return part.Hostname(env)
	}
	return ""
}

// ServiceHostnames are all the hostnames of a service in an environment:
// its own, and the short one if it has one (Short).
func (s *Stack) ServiceHostnames(env, service string) []string {
	h := s.ServiceHostname(env, service)
	switch short := Short(h); {
	case h == "":
		return nil
	case short != h:
		return []string{h, short}
	}
	return []string{h}
}

// Origins are the hostnames of an environment's page, its entry point:
// where a browser's calls to the environment's other public services come
// from.
func (s *Stack) Origins(env string) []string { return s.ServiceHostnames(env, s.Entrypoint) }

// Short is the shortest hostname that leads where the hostname host does:
// the app web is the page of its unit, so its main environment answers at
// the unit's own name too, todo for web.todo. No other app can have that
// name, as no two units share theirs.
func Short(host string) string {
	if app, unit, ok := strings.Cut(host, "."); ok && app == WebApp {
		return unit
	}
	return host
}

func (s *Stack) hostnames(env string) []string {
	var out []string
	for _, name := range s.ServiceNames() {
		out = append(out, s.ServiceHostnames(env, name)...)
	}
	return out
}

func (s *Stack) ServiceNames() []string     { return sortedKeys(s.Services) }
func (s *Stack) EnvironmentNames() []string { return sortedKeys(s.Environments) }

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}
