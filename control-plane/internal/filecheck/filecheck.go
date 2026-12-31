// Package filecheck checks a repo's files as Garrison will read them:
// every YAML and JSON file must parse, and Garrison's own files (a
// unit's stacks, its switch, migrations, restores; an app's build and
// upkeep; dashboards; an API's openapi.yaml) must be what their readers
// take. The Git server runs it on every push and posts the result as the
// check garrison/files, which a merge needs to have passed (docs/git.md);
// `garrison validate DIR` runs it on a folder, and the agents' tools before
// they propose.
//
// It checks one file at a time. What needs the rest of the installation
// (the agents a grant names, a stack's place, a restore's snapshot) stays
// with the approval check of the unit's config.
package filecheck

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path"
	"regexp"
	"slices"
	"strings"

	"garrison/control-plane/internal/agents"
	"garrison/control-plane/internal/blueprints"
	"garrison/control-plane/internal/gitserver"
	"garrison/control-plane/internal/runner"
	"garrison/control-plane/internal/stack"

	"gopkg.in/yaml.v3"
)

// Context is the check's name on a commit.
const Context = gitserver.FilesContext

// MaxSize is the largest file checked; larger ones are data, not
// configuration, and are passed.
const MaxSize = 2 << 20

// Kind is what a repo is, which decides what its files mean.
type Kind int

const (
	// App is a repo of code: an app, a topic, a website.
	App Kind = iota
	// Config is a unit's config repo.
	Config
	// PlatformConfig is garrison/config: agents, chains, models, storage.
	PlatformConfig
	// System is a system stack of garrison: garrison/<stack>.
	System
)

// KindOf is the kind of the repo unit/repo.
func KindOf(unit, repo string) Kind {
	switch {
	case repo == "config" && unit == "garrison":
		return PlatformConfig
	case repo == "config":
		return Config
	case unit == "garrison":
		return System
	}
	return App
}

// Check is Repo for the repo unit/repo, as the Git server's CheckFiles.
func Check(unit, repo string, files map[string][]byte) []string {
	return Repo(KindOf(unit, repo), unit, files)
}

// Repo checks the files of a repo of kind in unit, by their path in it:
// each problem as "path: why". Files that are deleted are not in files.
func Repo(kind Kind, unit string, files map[string][]byte) []string {
	var out []string
	paths := make([]string, 0, len(files))
	for p := range files {
		paths = append(paths, p)
	}
	slices.Sort(paths)
	for _, p := range paths {
		if why := File(kind, unit, p, files[p]); why != "" {
			out = append(out, p+": "+why)
		}
	}
	return out
}

// File checks one file of a repo of kind in unit; "" if it is fine.
func File(kind Kind, unit, p string, data []byte) string {
	if len(data) > MaxSize || templated(p, data) {
		return ""
	}
	if why := named(kind, p); why != "" {
		return why
	}
	switch ext := path.Ext(p); ext {
	case ".yaml", ".yml":
		if err := yamlDocs(data); err != nil {
			return err.Error()
		}
	case ".json":
		if !json.Valid(data) {
			var v any
			return "not valid JSON: " + jsonError(json.Unmarshal(data, &v), data)
		}
	default:
		return ""
	}
	return meaning(kind, unit, p, data)
}

// templated: a file that is filled in before it is read (a template's
// .tmpl, a Helm chart's templates/, Traefik's dynamic.yaml with a line of
// {{ if }}), which is no YAML as it stands.
func templated(p string, data []byte) bool {
	return strings.HasSuffix(p, ".tmpl") || strings.HasPrefix(p, "templates/") || strings.Contains(p, "/templates/") ||
		templateLine.Match(data)
}

// templateLine is a line that is a template's action: {{ if }}, {{- end }}.
var templateLine = regexp.MustCompile(`(?m)^[ \t]*\{\{`)

// named refuses files that Garrison would not find by their name: a
// stack, migration or restore ending in .yml.
func named(kind Kind, p string) string {
	if kind != Config || path.Ext(p) != ".yml" {
		return ""
	}
	for _, dir := range []string{stack.Dir, stack.MigrationDir, stack.RestoreDir, stack.MoveDir, stack.TransferDir} {
		if strings.HasPrefix(p, dir+"/") {
			return "name it " + strings.TrimSuffix(path.Base(p), ".yml") + ".yaml: Garrison reads only .yaml files in " + dir + "/"
		}
	}
	return ""
}

// yamlDocs parses every document of data, as YAML 1.1 readers such as
// kubectl do and YAML 1.2 ones such as Garrison's own.
func yamlDocs(data []byte) error {
	d := yaml.NewDecoder(bytes.NewReader(data))
	for {
		var v yaml.Node
		err := d.Decode(&v)
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("not valid YAML: %s", strings.TrimPrefix(err.Error(), "yaml: "))
		}
	}
}

// jsonError says where JSON broke, as a line.
func jsonError(err error, data []byte) string {
	var syn *json.SyntaxError
	if errors.As(err, &syn) {
		line := 1 + bytes.Count(data[:min(int(syn.Offset), len(data))], []byte("\n"))
		return fmt.Sprintf("line %d: %v", line, err)
	}
	if err == nil {
		return "it does not parse"
	}
	return err.Error()
}

// researchUnit is the unit for topics not yet a project of their own, where
// the chain find-out leaves its drafts of blueprints, in blueprint/.
const researchUnit = "research"

// meaning checks what Garrison reads in a file that parses.
func meaning(kind Kind, unit, p string, data []byte) string {
	errText := func(err error) string {
		if err == nil {
			return ""
		}
		return err.Error()
	}
	// Every repo: its build, its dashboards, its API's contract.
	switch {
	case p == runner.File:
		_, err := runner.Parse(data)
		return errText(err)
	case strings.HasPrefix(p, "dashboards/") && path.Ext(p) == ".json" && !strings.Contains(strings.TrimPrefix(p, "dashboards/"), "/"):
		var d map[string]any
		if json.Unmarshal(data, &d) != nil {
			return "a dashboard is a JSON object, as Grafana exports one"
		}
		if _, ok := d["panels"]; !ok {
			return "a dashboard has panels, as Grafana exports one"
		}
		return ""
	case path.Base(p) == "openapi.yaml" || path.Base(p) == "openapi.json":
		return openAPI(data)
	}
	switch kind {
	case App:
		if p == agents.RepoUpkeepFile || p == agents.LegacyRepoUpkeepFile {
			if _, why := agents.ParseUpkeep(data); len(why) > 0 {
				return strings.Join(why, "; ")
			}
		}
		// The draft of a blueprint in a research topic (the chain find-out).
		if draft, ok := strings.CutPrefix(p, "blueprint/"); ok && unit == researchUnit {
			return errText(blueprints.CheckFile(blueprints.Dir+"/draft/"+draft, data))
		}
	case Config:
		dir, name := path.Split(p)
		dir = strings.TrimSuffix(dir, "/")
		name = strings.TrimSuffix(name, ".yaml")
		switch {
		case p == agents.AutonomyFile:
			_, err := agents.ParseAutonomy(data)
			return errText(err)
		case p == agents.UpkeepFile:
			_, err := agents.ParseUnitUpkeep(data)
			return errText(err)
		case p == stack.DomainsFile:
			_, err := stack.ParseDomains(data)
			return errText(err)
		case dir == stack.Dir:
			_, err := stack.ParseIn(data, unit, name)
			return errText(err)
		case dir == stack.MigrationDir:
			_, err := stack.ParseMigration(data)
			return errText(err)
		case dir == stack.RestoreDir:
			_, err := stack.ParseRestore(data)
			return errText(err)
		case dir == stack.MoveDir:
			_, err := stack.ParseMove(data)
			return errText(err)
		case dir == stack.TransferDir:
			_, err := stack.ParseTransfer(data, unit)
			return errText(err)
		}
	case PlatformConfig:
		switch p {
		case stack.PoolsFile:
			_, err := stack.ParsePools(data)
			return errText(err)
		case stack.CopiesFile:
			_, err := stack.ParseCopies(data)
			return errText(err)
		case stack.HomeFile:
			_, err := stack.ParseHome(data)
			return errText(err)
		case stack.OffsiteFile:
			_, err := stack.ParseOffsite(data)
			return errText(err)
		}
		return errText(blueprints.CheckFile(p, data))
	}
	return ""
}

// openAPI checks an API's contract: an OpenAPI 3 document with its paths.
func openAPI(data []byte) string {
	var doc struct {
		OpenAPI string         `yaml:"openapi" json:"openapi"`
		Paths   map[string]any `yaml:"paths" json:"paths"`
	}
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return "an OpenAPI document is an object: " + err.Error()
	}
	if !strings.HasPrefix(doc.OpenAPI, "3.") {
		return `it needs "openapi: 3.x" at the top`
	}
	if len(doc.Paths) == 0 {
		return "it lists no paths"
	}
	for p := range doc.Paths {
		if !strings.HasPrefix(p, "/") {
			return fmt.Sprintf("path %q does not start with /", p)
		}
	}
	return ""
}
