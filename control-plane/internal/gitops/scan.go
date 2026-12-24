package gitops

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"garrison/control-plane/internal/agents"
	"garrison/control-plane/internal/events"
	"garrison/control-plane/internal/render"
	"garrison/control-plane/internal/system"
	"garrison/control-plane/internal/textcut"
)

// Known vulnerabilities of what runs (docs/agents.md, Upkeep). Once a day
// the deployer lists the images the pods really run, by digest: a tag does
// not say it, as a service keeps the image it was started with. Each is
// looked through by a scanner (Grype) in a pod of its own, which fetches the
// image and the public list of vulnerabilities and sends nothing of ours
// anywhere. It is other people's software reading every image, so it holds
// no secret: for the installation's own images it gets a token that pulls
// that one repo for a few minutes.
//
// Most of what a scanner finds matters little where it is. The feed tells
// only of what is urgent (Finding.Urgent), once; the rest is counted, in
// scan.json, which the gateway's list_vulnerabilities reads.

const (
	// ScanEvery is how often the running images are scanned.
	ScanEvery = 24 * time.Hour
	// ScanFile holds the last scan, in WorkDir.
	ScanFile = "scan.json"
	// scanFirst is how long after the first start the first scan waits: the
	// installer and what follows it have the machine to themselves.
	scanFirst = time.Hour
	// scanLimit is how long one image may take, the first one's download of
	// the list included.
	scanLimit = 30 * time.Minute
	// urgentEPSS: at least this likely to be attacked within 30 days, as
	// FIRST's Exploit Prediction Scoring System estimates.
	urgentEPSS = 0.1
	scanName   = "image-scan"
	scanMark   = "GARRISON-CVE"
)

// Finding is one vulnerability of an image.
type Finding struct {
	ID        string   `json:"id"`
	CVEs      []string `json:"cves,omitempty"` // its CVE numbers, when ID is another list's
	Severity  string   `json:"severity"`
	Package   string   `json:"package"`
	Version   string   `json:"version"`
	Fixed     string   `json:"fixed,omitempty"` // the package's version that mends it; empty: none yet
	Exploited bool     `json:"exploited,omitempty"`
	EPSS      float64  `json:"epss,omitempty"`
	Unsure    bool     `json:"unsure,omitempty"` // compared in a way that says little (unsure)
}

// Urgent: attackers use it already or likely soon, or it is critical and
// there is a fix to take.
func (f Finding) Urgent() bool {
	return f.Exploited || f.EPSS >= urgentEPSS || (f.Severity == "Critical" && f.Fixed != "")
}

// ImageScan is what was found in one image, and where it runs.
type ImageScan struct {
	Image  string         `json:"image"` // as the pod names it
	Digest string         `json:"digest"`
	Where  []ScanPlace    `json:"where"`
	Counts map[string]int `json:"counts,omitempty"` // by severity
	Fixed  int            `json:"fixed"`            // high and critical ones that have a fix
	Urgent []Finding      `json:"urgent,omitempty"`
	Unsure int            `json:"unsure,omitempty"` // left out of all of the above: Finding.Unsure
	Error  string         `json:"error,omitempty"`
}

// ScanPlace is a workload that runs an image.
type ScanPlace struct {
	Unit    string `json:"unit"`
	Stack   string `json:"stack"`
	Service string `json:"service"`
}

// Scan is one scan of everything that runs.
type Scan struct {
	Since  time.Time   `json:"since"`          // the deployer's first start, which the first scan waits after
	At     time.Time   `json:"at,omitzero"`    // when it ended
	Tried  time.Time   `json:"tried,omitzero"` // when the last one began
	Images []ImageScan `json:"images,omitempty"`
}

// In are the images that unit runs, the most pressing first.
func (s Scan) In(unit string) []ImageScan {
	var out []ImageScan
	for _, i := range s.Images {
		if slices.ContainsFunc(i.Where, func(p ScanPlace) bool { return p.Unit == unit }) {
			out = append(out, i)
		}
	}
	slices.SortStableFunc(out, func(a, b ImageScan) int {
		if len(a.Urgent) != len(b.Urgent) {
			return len(b.Urgent) - len(a.Urgent)
		}
		return b.Fixed - a.Fixed
	})
	return out
}

// ReadScan reads the last scan; one without At if there was none yet.
func ReadScan(workDir string) (Scan, error) {
	var s Scan
	data, err := os.ReadFile(filepath.Join(workDir, ScanFile))
	if errors.Is(err, fs.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return s, err
	}
	return s, json.Unmarshal(data, &s)
}

func (c *Config) writeScan(s Scan) error {
	data, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	tmp := filepath.Join(c.WorkDir, ScanFile+".tmp")
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, filepath.Join(c.WorkDir, ScanFile))
}

type scanState struct {
	mu      sync.Mutex
	running bool
}

// scanDue starts a scan when a day has passed since the last, beside the
// syncs: it takes a while, and nothing waits for it.
func (c *Config) scanDue(ctx context.Context, now time.Time) {
	if c.Scanner == "" || c.ScanOff {
		return
	}
	s, err := ReadScan(c.WorkDir)
	if err != nil {
		log.Printf("scan: %v", err)
		return
	}
	if s.Since.IsZero() {
		s.Since = now
		if err := c.writeScan(s); err != nil {
			log.Printf("scan: %v", err)
		}
		return
	}
	if now.Sub(s.Since) < scanFirst || now.Sub(s.Tried) < ScanEvery {
		return
	}
	c.startScan(ctx)
}

// startScan scans in the background, unless a scan runs; it tells which.
func (c *Config) startScan(ctx context.Context) bool {
	c.scan.mu.Lock()
	defer c.scan.mu.Unlock()
	if c.scan.running {
		return false
	}
	c.scan.running = true
	go func() {
		defer func() {
			c.scan.mu.Lock()
			c.scan.running = false
			c.scan.mu.Unlock()
		}()
		if err := c.scanAll(ctx); err != nil && ctx.Err() == nil {
			log.Printf("scan: %v", err)
		}
	}()
	return true
}

// ScanHandler starts a scan now, for who shows the platform's key.
func (c *Config) ScanHandler(ctx context.Context, key, header string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if key == "" || r.Header.Get(header) != key {
			http.Error(w, "not allowed", http.StatusForbidden)
			return
		}
		if c.Scanner == "" {
			http.Error(w, "no scanner is set up", http.StatusServiceUnavailable)
			return
		}
		if !c.startScan(ctx) {
			http.Error(w, "a scan runs already", http.StatusConflict)
			return
		}
		w.WriteHeader(http.StatusAccepted)
	})
}

// scanAll scans every image that runs, one after another, and tells of what
// is urgent and was not told of before.
func (c *Config) scanAll(ctx context.Context) error {
	prev, err := ReadScan(c.WorkDir)
	if err != nil {
		return err
	}
	images, err := c.runningImages(ctx)
	if err != nil {
		return err
	}
	prev.Tried = time.Now().UTC()
	if err := c.writeScan(prev); err != nil {
		return err
	}
	if err := c.scanSetup(ctx); err != nil {
		return err
	}
	next := Scan{Since: prev.Since, Tried: prev.Tried}
	failed := 0
	for i, img := range images {
		found, err := c.scanImage(ctx, i, img)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			// What was found in it before still counts, and is not told
			// again as new when it can be scanned the next time.
			failed++
			log.Printf("scan: %s: %v", img.Image, err)
			if j := slices.IndexFunc(prev.Images, func(o ImageScan) bool { return o.Digest == img.Digest }); j >= 0 {
				old := prev.Images[j]
				old.Where = img.Where
				img = old
			}
			img.Error = err.Error()
		} else {
			img.count(found)
		}
		next.Images = append(next.Images, img)
	}
	next.At = time.Now().UTC()
	if err := c.writeScan(next); err != nil {
		return err
	}
	c.tellScan(ctx, prev, next)
	log.Printf("scan: %d images looked through, %d could not be", len(images)-failed, failed)
	return nil
}

func (i *ImageScan) count(found []Finding) {
	i.Counts, i.Fixed, i.Urgent, i.Unsure = map[string]int{}, 0, nil, 0
	for _, f := range found {
		if f.Unsure {
			i.Unsure++
			continue
		}
		i.Counts[f.Severity]++
		if f.Fixed != "" && (f.Severity == "High" || f.Severity == "Critical") {
			i.Fixed++
		}
		if f.Urgent() {
			i.Urgent = append(i.Urgent, f)
		}
	}
	slices.SortStableFunc(i.Urgent, func(a, b Finding) int {
		switch {
		case a.Exploited != b.Exploited:
			if a.Exploited {
				return -1
			}
			return 1
		case a.EPSS > b.EPSS:
			return -1
		case a.EPSS < b.EPSS:
			return 1
		}
		return 0
	})
}

// tellScan puts what is urgent in the feed of whom it concerns, one event
// per stack, for the findings that stack did not have at the last scan.
func (c *Config) tellScan(ctx context.Context, prev, next Scan) {
	type key struct{ unit, stack string }
	known := map[string]bool{}
	each := func(s Scan, do func(k key, img ImageScan, f Finding, id string)) {
		for _, img := range s.Images {
			for _, p := range img.Where {
				for _, f := range img.Urgent {
					k := key{p.Unit, p.Stack}
					do(k, img, f, k.unit+"/"+k.stack+"/"+f.ID) // once, in however many packages
				}
			}
		}
	}
	each(prev, func(_ key, _ ImageScan, _ Finding, id string) { known[id] = true })
	lines, exploited := map[key][]string{}, map[key]bool{}
	var keys []key
	each(next, func(k key, img ImageScan, f Finding, id string) {
		if known[id] {
			return
		}
		known[id] = true
		if lines[k] == nil {
			keys = append(keys, k)
		}
		lines[k] = append(lines[k], "- "+f.String()+", in "+img.Image)
		exploited[k] = exploited[k] || f.Exploited
	})
	for _, k := range keys {
		n := len(lines[k])
		title := fmt.Sprintf("%s has %d urgent known %s", k.stack, n, map[bool]string{true: "vulnerability", false: "vulnerabilities"}[n == 1])
		if exploited[k] {
			title += ", used by attackers already"
		}
		shown := lines[k]
		if n > 20 {
			shown = append(slices.Clone(shown[:20]), fmt.Sprintf("- and %d more", n-20))
		}
		c.record(ctx, events.Event{Kind: events.KindVulnerability, Status: events.StatusFailed, Unit: k.unit, Audience: events.AudienceMembers, Title: title,
			Detail: strings.Join(shown, "\n") + "\n\nA newer release of the image usually mends them. Whether one can be reached here depends on the app; the sentry can look into it.",
			Key:    "vulnerability:" + k.unit + "/" + k.stack + "@" + next.Tried.Format(time.RFC3339)})
	}
}

// String is a finding in one line.
func (f Finding) String() string {
	s := f.ID
	if len(f.CVEs) > 0 && !slices.Contains(f.CVEs, f.ID) {
		s += " (" + strings.Join(f.CVEs, ", ") + ")"
	}
	s += fmt.Sprintf(": %s, %s %s", strings.ToLower(f.Severity), f.Package, f.Version)
	if f.Fixed != "" {
		s += ", fixed in " + f.Fixed
	} else {
		s += ", no fix yet"
	}
	if f.Exploited {
		s += ", used by attackers already"
	} else if f.EPSS >= urgentEPSS {
		s += fmt.Sprintf(", %.0f%% likely to be attacked within 30 days", f.EPSS*100)
	}
	return s
}

// buildsNamespace is where the repos' builds run (internal/runner).
const buildsNamespace = "garrison-builds"

// runningImages lists the images of the running pods' containers, each once,
// with the workloads that run it.
func (c *Config) runningImages(ctx context.Context) ([]ImageScan, error) {
	out, err := c.Run(ctx, nil, nil, "kubectl", "get", "pods", "--all-namespaces", "--field-selector", "status.phase=Running", "--output", "json")
	if err != nil {
		return nil, err
	}
	var l struct {
		Items []struct {
			Metadata struct {
				Name      string            `json:"name"`
				Namespace string            `json:"namespace"`
				Labels    map[string]string `json:"labels"`
			} `json:"metadata"`
			Status struct {
				ContainerStatuses []struct {
					Name    string `json:"name"`
					Image   string `json:"image"`
					ImageID string `json:"imageID"`
				} `json:"containerStatuses"`
			} `json:"status"`
		} `json:"items"`
	}
	if err := json.Unmarshal(out, &l); err != nil {
		return nil, fmt.Errorf("kubectl get pods: %w", err)
	}
	by := map[string]*ImageScan{}
	for _, p := range l.Items {
		if p.Metadata.Namespace == buildsNamespace {
			continue // a build's steps: gone in minutes, and what they make is scanned where it runs
		}
		labels := p.Metadata.Labels
		place := ScanPlace{Unit: labels[render.LabelUnit], Stack: labels[render.LabelStack]}
		if place.Unit == "" {
			place.Unit, place.Stack = agents.PlatformUnit, labels[system.StackLabel]
		}
		if place.Stack == "" {
			place.Stack = p.Metadata.Namespace // Kubernetes' own, KubeVirt's, sandboxes
		}
		for _, s := range p.Status.ContainerStatuses {
			_, digest, ok := strings.Cut(s.ImageID, "@")
			if !ok {
				continue // no registry's image: nothing to fetch it by
			}
			img := by[digest]
			if img == nil {
				img = &ImageScan{Image: s.Image, Digest: s.ImageID}
				by[digest] = img
			}
			place.Service = s.Name
			if !slices.Contains(img.Where, place) {
				img.Where = append(img.Where, place)
			}
		}
	}
	list := make([]ImageScan, 0, len(by))
	for _, i := range by {
		list = append(list, *i)
	}
	sort.Slice(list, func(i, j int) bool { return list[i].Digest < list[j].Digest })
	return list, nil
}

// scanTemplate has Grype print a line per finding, its fields between tabs.
const scanTemplate = "{{- range .Matches}}\n" + scanMark + "\t{{.Vulnerability.ID}}\t{{.Vulnerability.Severity}}\t{{.Vulnerability.Fix.State}}\t{{join \",\" .Vulnerability.Fix.Versions}}\t{{.Artifact.Name}}\t{{.Artifact.Version}}\t{{len .Vulnerability.KnownExploited}}\t{{range $i, $e := .Vulnerability.EPSS}}{{if eq $i 0}}{{$e.EPSS}}{{end}}{{end}}\t{{range $i, $r := .RelatedVulnerabilities}}{{if $i}},{{end}}{{$r.ID}}{{end}}\t{{.Artifact.Type}}\t{{.Vulnerability.Namespace}}\t{{$.Distro.Name}} {{join \" \" $.Distro.IDLike}}\n{{- end}}\n" + scanMark + "-END\n"

// scanSetup applies what every scan shares: the volume the list of
// vulnerabilities is kept in (about 4 GB), and the template.
func (c *Config) scanSetup(ctx context.Context) error {
	return c.applyJSON(ctx,
		map[string]any{"apiVersion": "v1", "kind": "PersistentVolumeClaim", "metadata": map[string]any{"name": scanName, "namespace": system.Namespace},
			"spec": map[string]any{"accessModes": []string{"ReadWriteOnce"}, "resources": map[string]any{"requests": map[string]string{"storage": "10Gi"}}}},
		map[string]any{"apiVersion": "v1", "kind": "ConfigMap", "metadata": map[string]any{"name": scanName, "namespace": system.Namespace},
			"data": map[string]string{"lines.tmpl": scanTemplate}})
}

func (c *Config) applyJSON(ctx context.Context, objects ...map[string]any) error {
	data, err := json.Marshal(map[string]any{"apiVersion": "v1", "kind": "List", "items": objects})
	if err != nil {
		return err
	}
	_, err = c.Run(ctx, nil, data, "kubectl", "apply", "--filename", "-")
	return err
}

// scanImage looks through one image, in a Job of its own that is gone
// afterwards.
func (c *Config) scanImage(ctx context.Context, n int, img ImageScan) ([]Finding, error) {
	ctx, cancel := context.WithTimeout(ctx, scanLimit+time.Minute)
	defer cancel()
	name := fmt.Sprintf("%s-%d", scanName, n)
	remove := func(ctx context.Context) error {
		_, err := c.Run(ctx, nil, nil, "kubectl", "delete", "job", name, "--namespace", system.Namespace, "--ignore-not-found", "--cascade=foreground")
		return err
	}
	if err := remove(ctx); err != nil {
		return nil, err
	}
	job, err := c.scanJob(ctx, name, img.Digest)
	if err != nil {
		return nil, err
	}
	if err := c.applyJSON(ctx, job); err != nil {
		return nil, err
	}
	defer remove(context.WithoutCancel(ctx))
	for {
		out, err := c.Run(ctx, nil, nil, "kubectl", "get", "job", name, "--namespace", system.Namespace, "--output", "jsonpath={.status.succeeded}/{.status.conditions[?(@.type==\"Failed\")].reason}")
		if err != nil {
			return nil, err
		}
		succeeded, reason, _ := strings.Cut(strings.TrimSpace(string(out)), "/")
		if succeeded == "1" || reason != "" {
			logs, err := c.Run(ctx, nil, nil, "kubectl", "logs", "job/"+name, "--namespace", system.Namespace, "--tail", "-1")
			if err != nil {
				return nil, fmt.Errorf("its result: %w", err)
			}
			if reason != "" {
				return nil, fmt.Errorf("the scanner failed (%s): %s", reason, textcut.To(lastLine(string(logs)), 300))
			}
			return parseScan(string(logs))
		}
		select {
		case <-ctx.Done():
			return nil, errors.New("the scanner took too long")
		case <-time.After(scanPoll):
		}
	}
}

// scanPoll is how often a running scan is looked at.
var scanPoll = 5 * time.Second

var ownImage = regexp.MustCompile(`^([a-z0-9._-]+/[a-z0-9._-]+)@sha256:[0-9a-f]{64}$`)

// scanJob is the scan of image, named by its digest: no rights in the
// cluster, no privileges, nothing of the platform's but the installation's
// public certificate, and, for its own images, a token that pulls one repo.
func (c *Config) scanJob(ctx context.Context, name, image string) (map[string]any, error) {
	env := []map[string]any{
		{"name": "HOME", "value": "/tmp"},
		{"name": "GRYPE_DB_CACHE_DIR", "value": "/db"},
		{"name": "GRYPE_CHECK_FOR_APP_UPDATE", "value": "false"},
		{"name": "GOMEMLIMIT", "value": "1500MiB"},
	}
	host := "git." + c.Domain
	if own, ok := strings.CutPrefix(image, host+"/"); ok {
		m := ownImage.FindStringSubmatch(own)
		if m == nil {
			return nil, fmt.Errorf("%s is no image of a repo", image)
		}
		r := &registry{c: c, scopes: []string{"repository:" + m[1] + ":pull"}}
		if err := r.sign(ctx); err != nil {
			return nil, err
		}
		env = append(env,
			map[string]any{"name": "GRYPE_REGISTRY_AUTH_AUTHORITY", "value": host},
			map[string]any{"name": "GRYPE_REGISTRY_AUTH_TOKEN", "value": r.token},
			map[string]any{"name": "GRYPE_REGISTRY_CA_CERT", "value": "/trust/trust.crt"})
	}
	return map[string]any{
		"apiVersion": "batch/v1", "kind": "Job",
		"metadata": map[string]any{"name": name, "namespace": system.Namespace},
		"spec": map[string]any{
			"backoffLimit": 0, "activeDeadlineSeconds": int(scanLimit.Seconds()), "ttlSecondsAfterFinished": 3600,
			"template": map[string]any{
				"metadata": map[string]any{"labels": map[string]string{"app": scanName}},
				"spec": map[string]any{
					"restartPolicy": "Never", "automountServiceAccountToken": false, "enableServiceLinks": false,
					"securityContext": map[string]any{"runAsNonRoot": true, "runAsUser": 65532, "runAsGroup": 65532, "fsGroup": 65532, "seccompProfile": map[string]string{"type": "RuntimeDefault"}},
					"containers": []map[string]any{{
						"name": "scan", "image": c.Scanner, "env": env,
						"args": []string{"registry:" + image, "--quiet", "--output", "template", "--template", "/template/lines.tmpl"},
						"securityContext": map[string]any{"allowPrivilegeEscalation": false, "readOnlyRootFilesystem": true,
							"capabilities": map[string]any{"drop": []string{"ALL"}}},
						"resources": map[string]any{"requests": map[string]string{"cpu": "100m", "memory": "256Mi"}, "limits": map[string]string{"memory": "2Gi", "cpu": "2"}},
						"volumeMounts": []map[string]any{
							{"name": "db", "mountPath": "/db"}, {"name": "tmp", "mountPath": "/tmp"},
							{"name": "template", "mountPath": "/template", "readOnly": true}, {"name": "trust", "mountPath": "/trust", "readOnly": true},
						},
					}},
					"volumes": []map[string]any{
						{"name": "db", "persistentVolumeClaim": map[string]string{"claimName": scanName}},
						{"name": "tmp", "emptyDir": map[string]any{}},
						{"name": "template", "configMap": map[string]string{"name": scanName}},
						{"name": "trust", "secret": map[string]any{"secretName": "tls", "items": []map[string]string{{"key": "trust.crt", "path": "trust.crt"}}}},
					},
				},
			},
		},
	}, nil
}

// packagesOf is the kind of package each distribution's list of
// vulnerabilities is about.
var packagesOf = map[string]string{
	"redhat": "rpm", "almalinux": "rpm", "rocky": "rpm", "oracle": "rpm", "amazon": "rpm", "sles": "rpm",
	"debian": "deb", "ubuntu": "deb",
	"alpine": "apk", "wolfi": "apk", "chainguard": "apk",
}

// unsure: a finding in a package of kind, from the list namespace, in an
// image of distro, says little about the image. Two cases, both common in
// KubeVirt's images:
//   - a package was compared with another distribution's list, whose version
//     numbers mean something else: Debian's packages in an image that calls
//     itself CentOS;
//   - a program without its package was compared by its maker's version
//     number, in an image of Red Hat's family, which mends its programs
//     without changing that number.
func unsure(kind, namespace string, distro []string) bool {
	list, _, _ := strings.Cut(namespace, ":")
	if want := packagesOf[list]; want != "" && slices.Contains([]string{"rpm", "deb", "apk"}, kind) && kind != want {
		return true
	}
	return kind == "binary" && slices.ContainsFunc(distro, func(d string) bool { return d == "redhat" || d == "rhel" })
}

// parseScan reads the scanner's lines; without the last one it was cut off.
func parseScan(out string) ([]Finding, error) {
	var found []Finding
	seen := map[string]bool{}
	for line := range strings.Lines(out) {
		line = strings.TrimRight(line, "\r\n")
		if line == scanMark+"-END" {
			return found, nil
		}
		f := strings.Split(line, "\t")
		if f[0] != scanMark {
			continue
		}
		if len(f) != 13 {
			return nil, fmt.Errorf("a line of the scanner is not as expected: %q", line)
		}
		x := Finding{ID: f[1], Severity: f[2], Package: f[5], Version: f[6], Exploited: f[7] != "0"}
		if f[3] == "fixed" {
			x.Fixed = f[4]
		}
		x.EPSS, _ = strconv.ParseFloat(f[8], 64)
		if f[9] != "" {
			x.CVEs = strings.Split(f[9], ",")
		}
		x.Unsure = unsure(f[10], f[11], strings.Fields(f[12]))
		if k := x.ID + " " + x.Package + " " + x.Version; !seen[k] {
			seen[k] = true
			found = append(found, x)
		}
	}
	return nil, errors.New("the scanner's result is cut off")
}
