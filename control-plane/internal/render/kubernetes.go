// Package render turns a stack into what Kubernetes deploys: one namespace
// per environment, a Deployment and a Service per service, an Ingress per
// routed service. The stack format names no orchestrator.
package render

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"maps"
	"path"
	"slices"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	"garrison/control-plane/internal/stack"
)

// Names the system stack provides. They are part of the platform's public
// contract with rendered stacks; see platform/contracts.
const (
	TraefikEntrypoint = "websecure" // HTTPS entry point with the wildcard certificate
	// SSOMiddleware is the sign-in in front of private apps: Garrison's
	// people, and guests with a share link of the app (internal/door).
	SSOMiddleware = "sso-app@file"
	// SSOUnitMiddleware is the same for apps that only their unit's people
	// open (private: unit), and guests with a share link.
	SSOUnitMiddleware = "sso-unit@file"
	// SSOPublicMiddleware is the one of the realm public, where anyone may
	// sign up (signin: public).
	SSOPublicMiddleware = "sso-public@file"
	// OwnPublicMiddleware is the same at a unit's own domain, where the
	// login proxy's cookie does not reach (internal/door).
	OwnPublicMiddleware = "sso-own-public@file"
	// PullSecret is the Secret pods pull the installation's images with;
	// the deployer copies it into each app's namespace.
	PullSecret = "registry-pull"

	// Labels of every app object: its unit, app (the stack file's
	// name) and environment.
	LabelUnit        = "garrison.unit"
	LabelApp         = "garrison.app"
	LabelEnvironment = "garrison.environment"
	// LabelStack names the environment's stack, as system stacks do
	// (system.StackLabel): applying it again prunes what it no longer has.
	LabelStack = "garrison.io/stack"
	// LabelService names the service a pod belongs to, within its namespace.
	LabelService = "garrison.io/service"
	// LabelStored marks a Secret that holds a stored secret (secrets/ in the
	// unit's config) rather than a generated one.
	LabelStored = "garrison.stored"

	GPUResource     = "nvidia.com/gpu" // what the NVIDIA device plugin offers per GPU
	GPURuntimeClass = "nvidia"         // the RuntimeClass of NVIDIA's runtime

	// A private environment's proof that a request came through the
	// sign-in. Traefik adds the environment's ingress key to what it passes
	// on, in IngressHeader; the app has the key in IngressKeyEnv and
	// believes the sign-in's headers only with it. Apps of other
	// namespaces cannot reach it past Traefik (each environment's
	// NetworkPolicy); the key keeps it so if they ever could.
	IngressHeader = "X-Garrison-Ingress"
	IngressKeyEnv = "GARRISON_INGRESS_KEY"
)

type Options struct {
	Environment string // environment to render
	Domain      string // installation domain, e.g. example.com
	DataRoot    string // where the ZFS pool is mounted; defaults to DefaultDataRoot
	Commit      string // the environment's commit, for {{commit}} in images
	// Commits are other repos' commits, by repo, for {{commit:<repo>}} in
	// images (stack.RepoCommitPlaceholder).
	Commits map[string]string
	// IngressKey, if set, is the ingress key of a private environment (see
	// IngressHeader): letters and digits only. Empty: none.
	IngressKey string
	// Secrets are the unit's stored secrets this environment gets, by
	// name (secrets/<name>.yaml in its config, decrypted); every other
	// secret a service names has a generated value.
	Secrets map[string]Stored
	// Members are the unit's people, its admins and members, for
	// {{members}} in a service's env: their names, comma-separated.
	Members []string
	// MainAddress is the main machine's own address on the pod network, as
	// a CIDR of one address (10.42.0.0/32): Traefik's, on the host's
	// network there, as pods on other machines see it. Empty on one machine
	// alone, where the host's traffic to its pods always passes.
	MainAddress string
	// Network is the machines' addresses, for the rules on outgoing traffic,
	// and Devices what of the home's network this environment may reach
	// (stack.HomeFile).
	Network Network
	Devices []stack.Device
	// TLS is the unit's certificate for its apps' addresses, *.<unit>.<domain>
	// (certs.CA.Unit): the ingresses name it, and apply makes it the
	// Secret TLSSecret of the namespace. nil: Traefik's default certificate.
	TLS *Cert
	// CertResolver is Traefik's ACME certificate resolver (TLS_MODE
	// letsencrypt): the ingresses ask it for the unit's certificate, of
	// <unit>.<domain> and *.<unit>.<domain>, the same names as TLS's, and TLS is
	// not used. Empty: TLS.
	CertResolver string
	// Domains are the unit's own domains that lead to this machine
	// (stack.DomainsFile). The main environment answers there too, and its
	// page's old address sends people on.
	Domains *stack.Domains
	// PoolKinds is the kind of disk of each pool, by "<machine>/<pool>":
	// nvme, ssd, hdd or file, for placing new volumes (apply); nil when not
	// known.
	PoolKinds map[string]string
	// PoolTrouble is what is wrong with a pool, by "<machine>/<pool>": a
	// drive that dropped out, errors, SMART failing (storage.Pool.Trouble).
	// A new volume goes on a pool without trouble where one fits.
	PoolTrouble map[string]string
	// Halted are the VM services a person stopped in the app, by name
	// (kube.StoppedAnnotation): they stay stopped at this deploy.
	Halted map[string]bool
}

// runStrategy is KubeVirt's for a VM: Always, or Halted if stopped.
func runStrategy(halted bool) string {
	if halted {
		return "Halted"
	}
	return "Always"
}

// Cert is a certificate, followed by its CA's, and its key; PEM.
type Cert struct{ Chain, Key []byte }

// ACMEResolver is Traefik's certificate resolver (garrison/traefik) with
// TLS_MODE letsencrypt.
const ACMEResolver = "acme"

// OwnResolver is Traefik's certificate resolver for the units' own domains:
// the proof is given at the domain itself.
const OwnResolver = "own"

// TLSSecret is the Secret of an environment's namespace that holds its
// unit's certificate.
const TLSSecret = "unit-tls"

// Stored is the value of a stored secret, and its version, which pods carry
// as an annotation, so a new version restarts them.
type Stored struct {
	Value   string
	Version string // letters and digits, e.g. a hash of the encrypted file
}

// Registry is the installation's image registry: the Git server's, at git.garrison.<domain>.
func Registry(domain string) string { return "git.garrison." + domain }

// Image fills in an image's placeholders: {{registry}} is the installation's
// registry, {{commit}} the first 12 characters of the environment's commit,
// so a pipeline's image for each commit is deployed with that commit.
func Image(image, domain, commit string) string { return ImageWith(image, domain, commit, nil) }

// ImageWith is Image, with {{commit:<repo>}} the first 12 characters of
// commits[repo]; one not in commits stays as it is.
func ImageWith(image, domain, commit string, commits map[string]string) string {
	image = stack.RegistryPlaceholder.ReplaceAllLiteralString(image, Registry(domain))
	image = stack.RepoCommitPlaceholder.ReplaceAllStringFunc(image, func(m string) string {
		if c, ok := commits[stack.RepoCommitPlaceholder.FindStringSubmatch(m)[1]]; ok {
			return short(c)
		}
		return m
	})
	return stack.CommitPlaceholder.ReplaceAllLiteralString(image, short(commit))
}

func short(commit string) string { return commit[:min(12, len(commit))] }

// DefaultDataRoot is where the installer mounts the dataset that holds all
// units. The ZFS dataset name is this path without the leading slash.
const DefaultDataRoot = "/garrison/ns"

// StackName is the stack name of an environment. Hostnames are unique
// across the installation, so the environment's hostname is used.
func StackName(s *stack.Stack, env string) string { return s.Hostname(env) }

// Namespace is the Kubernetes namespace of an environment: app-<stack>,
// shortened with a hash where that would pass 63 characters.
func Namespace(s *stack.Stack, env string) string { return NamespaceOf(StackName(s, env)) }

// NamespaceOf is the namespace of the stack called name, <label>.<unit>:
// app-<unit>-<label>, as a namespace has no dots.
func NamespaceOf(name string) string {
	ns := "app-" + name
	if label, unit, ok := strings.Cut(name, "."); ok {
		ns = "app-" + unit + "-" + label
	}
	if len(ns) <= 63 {
		return ns
	}
	sum := sha256.Sum256([]byte(name))
	return strings.TrimRight(ns[:50], "-") + "-" + hex.EncodeToString(sum[:4])
}

// DatasetPath is where an environment's own dataset is mounted on the host.
func DatasetPath(root string, s *stack.Stack, env, dataset string) string {
	return path.Join(root, s.Unit, "stacks", s.Label(env), dataset)
}

// SharePath is where a unit's shared library was mounted on the host,
// before shares became volumes of OpenEBS; ShareDataset is the dataset now.
func SharePath(root, unit, share string) string {
	return path.Join(root, unit, "shares", share)
}

// An environment's volume and a unit's share each are a ZFSVolume of OpenEBS
// ZFS LocalPV, whose dataset is <its parent>/<its name>, and whose name is
// unique among them: an environment's <stack>.<dataset>, a share's
// <unit>.shares.<share>. Units, stacks and datasets are named without dots.
// A PersistentVolume of each, in each namespace that mounts it, binds the
// claim there; the deployer writes both (apply/volumes.go).

// StorageClass is the StorageClass of the volumes (garrison/openebs).
const StorageClass = "garrison-zfs"

// VolumeName is the ZFSVolume, and the PersistentVolume, of an environment's dataset.
func VolumeName(s *stack.Stack, env, dataset string) string { return StackName(s, env) + "." + dataset }

// ShareVolume is the ZFSVolume of a unit's share.
func ShareVolume(unit, share string) string { return unit + ".shares." + share }

// SharePV is the PersistentVolume of a unit's share in the namespace ns.
func SharePV(unit, share, ns string) string { return ShareVolume(unit, share) + "." + ns }

// EnvParent is the dataset that holds an environment's datasets.
func EnvParent(root string, s *stack.Stack, env string) string {
	return strings.TrimPrefix(path.Join(root, s.Unit, "stacks", s.Label(env)), "/")
}

// ShareParent is the dataset that holds a unit's shares.
func ShareParent(root, unit string) string {
	return strings.TrimPrefix(path.Join(root, unit, "shares"), "/")
}

// VolumeDataset is the dataset of an environment's volume.
func VolumeDataset(root string, s *stack.Stack, env, dataset string) string {
	return EnvParent(root, s, env) + "/" + VolumeName(s, env, dataset)
}

// ShareDataset is the dataset of a unit's share.
func ShareDataset(root, unit, share string) string {
	return ShareParent(root, unit) + "/" + ShareVolume(unit, share)
}

// DataClaim and ShareClaim are the PersistentVolumeClaims of an
// environment's dataset and of a share, in the environment's namespace.
func DataClaim(dataset string) string { return "data-" + dataset }
func ShareClaim(share string) string  { return "share-" + strings.ReplaceAll(share, "/", "-") }

// ShareSize is the size of a share's volume, which sets no limit of its
// own: a share has no size in the stack file; its pool's free space is what
// it has.
const ShareSize = "1Ti"

type object = map[string]any

func meta(name, namespace string, labels map[string]string, annotations map[string]string) object {
	m := object{"name": name, "labels": labels}
	if namespace != "" {
		m["namespace"] = namespace
	}
	if len(annotations) > 0 {
		m["annotations"] = annotations
	}
	return m
}

// Kubernetes renders one environment of a stack as Kubernetes objects, a
// YAML document each, for kubectl apply: its namespace and NetworkPolicies,
// and per service a Deployment (a VirtualMachine for a VM), a Service and,
// if routed, an Ingress (with the Middleware of its ingress key, in a
// private environment).
func Kubernetes(s *stack.Stack, o Options) ([]byte, error) {
	env, ok := s.Environments[o.Environment]
	if !ok {
		return nil, fmt.Errorf("stack %s has no environment %q", s.Name, o.Environment)
	}
	if o.Domain == "" {
		return nil, fmt.Errorf("domain is required")
	}
	if o.DataRoot == "" {
		o.DataRoot = DefaultDataRoot
	}
	ns := Namespace(s, o.Environment)
	stackName := StackName(s, o.Environment)
	labels := func(extra ...string) map[string]string {
		l := map[string]string{LabelUnit: s.Unit, LabelApp: s.Name, LabelEnvironment: o.Environment, LabelStack: stackName}
		for i := 0; i+1 < len(extra); i += 2 {
			l[extra[i]] = extra[i+1]
		}
		return l
	}
	from := []object{{"podSelector": object{}}}
	if o.MainAddress != "" {
		// Traefik, from the main machine, to pods on the others.
		from = append(from, object{"ipBlock": object{"cidr": o.MainAddress}})
	}
	objs := []object{NamespaceObject(s, o.Environment),
		// The environment's pods reach each other, as on a network of their
		// own; nothing else reaches them but Traefik, on the machine.
		{"apiVersion": "networking.k8s.io/v1", "kind": "NetworkPolicy",
			"metadata": meta("stack", ns, labels(), nil),
			"spec": object{"podSelector": object{}, "policyTypes": []string{"Ingress"},
				"ingress": []object{{"from": from}}}},
		Outgoing(ns, labels(), o.Network, o.Devices),
	}
	for _, name := range s.ServiceNames() {
		svc := s.Services[name]
		routed := s.ServiceHostname(o.Environment, name)
		key := ingressKey(s, o, name, svc)
		if svc.VM != nil {
			// A VM in place of a container: its pod (virt-launcher) carries
			// the same labels, so the Service and Ingress below reach it.
			objs = append(objs, vmObject(name, ns, svc, labels(LabelService, name), o.Halted[name]))
		} else {
			pod, annotations := podOf(s, o, name, svc, key)
			podMeta := object{"labels": labels(LabelService, name)}
			if len(annotations) > 0 {
				podMeta["annotations"] = annotations
			}
			spec := object{
				"replicas": max(svc.Replicas, 1),
				"selector": object{"matchLabels": map[string]string{LabelService: name}},
				"template": object{"metadata": podMeta, "spec": pod},
			}
			if len(svc.Volumes) > 0 {
				// One pod on its data at a time.
				spec["strategy"] = object{"type": "Recreate"}
			}
			objs = append(objs, object{"apiVersion": "apps/v1", "kind": "Deployment", "metadata": meta(name, ns, labels(LabelService, name), nil), "spec": spec})
		}

		// The service's name in the namespace, as on a Swarm network: headless,
		// so it resolves to its pod whatever port is asked for.
		svcSpec := object{"clusterIP": "None", "selector": map[string]string{LabelService: name}}
		if svc.Port > 0 {
			svcSpec["ports"] = []object{{"name": "http", "port": svc.Port}}
		}
		objs = append(objs, object{"apiVersion": "v1", "kind": "Service", "metadata": meta(name, ns, labels(LabelService, name), nil), "spec": svcSpec})

		if routed == "" {
			continue
		}
		ingressAnn := map[string]string{"traefik.ingress.kubernetes.io/router.entrypoints": TraefikEntrypoint}
		var chain []string
		if name != s.Entrypoint {
			// The page of the environment calls it from another address: a
			// browser allows that only if the answers say so. First in the
			// chain, so that the browser's question before a call (preflight),
			// which carries no sign-in, is answered here, and so that the
			// sign-in's own answers can be told from a failure.
			objs = append(objs, corsObject(name+"-cors", ns, origins(s, o), labels()))
			chain = append(chain, ns+"-"+name+"-cors@kubernetescrd")
		}
		if env.SignedIn() {
			mw := SSOMiddleware
			switch env.Private {
			case stack.ForUnit:
				mw = SSOUnitMiddleware
			case stack.ForNobody:
				mw = SSOPublicMiddleware
			}
			if key != "" {
				objs = append(objs, object{"apiVersion": "traefik.io/v1alpha1", "kind": "Middleware",
					"metadata": meta(name+"-ingress", ns, labels(), nil),
					"spec":     object{"headers": object{"customRequestHeaders": map[string]string{IngressHeader: key}}}})
				mw += "," + ns + "-" + name + "-ingress@kubernetescrd"
			}
			chain = append(chain, mw)
		}
		if len(chain) > 0 {
			ingressAnn["traefik.ingress.kubernetes.io/router.middlewares"] = strings.Join(chain, ",")
		}
		if own := o.Domains.Hosts(s, o.Environment, name); len(own) > 0 {
			ann := maps.Clone(ingressAnn)
			ann["traefik.ingress.kubernetes.io/router.tls.certresolver"] = OwnResolver
			if mw := ann["traefik.ingress.kubernetes.io/router.middlewares"]; mw != "" {
				ann["traefik.ingress.kubernetes.io/router.middlewares"] = strings.Replace(mw, SSOPublicMiddleware, OwnPublicMiddleware, 1)
			}
			objs = append(objs, object{"apiVersion": "networking.k8s.io/v1", "kind": "Ingress",
				"metadata": meta(name+"-own", ns, labels(LabelService, name), ann),
				"spec":     object{"rules": ingressRules(name, own), "tls": []object{{"hosts": own}}}})
			if name == s.Entrypoint {
				// One address in the browser: a page at the old one would
				// call its back end at the new one, where the browser does
				// not send its sign-in along. The back end's old address
				// stays as it is, as a browser follows no redirect of a
				// question before a call.
				objs = append(objs, object{"apiVersion": "traefik.io/v1alpha1", "kind": "Middleware", "metadata": meta(name+"-moved", ns, labels(), nil),
					"spec": object{"redirectRegex": object{"regex": "^https://[^/]+/(.*)", "replacement": "https://" + own[0] + "/${1}", "permanent": false}}})
				ingressAnn["traefik.ingress.kubernetes.io/router.middlewares"] = ns + "-" + name + "-moved@kubernetescrd"
			}
		}
		hosts := []string{routed + "." + o.Domain}
		if short := stack.Short(routed); short != routed {
			hosts = append(hosts, short+"."+o.Domain)
		}
		ingSpec := object{"rules": ingressRules(name, hosts)}
		switch {
		case o.CertResolver != "":
			// One certificate per unit, as with TLS: Traefik asks for it once
			// and serves it to every app of the unit.
			main, sans := s.Unit+"."+o.Domain, "*."+s.Unit+"."+o.Domain
			if s.Unit == "" {
				main, sans = routed+"."+o.Domain, ""
			}
			ingressAnn["traefik.ingress.kubernetes.io/router.tls.certresolver"] = o.CertResolver
			ingressAnn["traefik.ingress.kubernetes.io/router.tls.domains.0.main"] = main
			if sans != "" {
				ingressAnn["traefik.ingress.kubernetes.io/router.tls.domains.0.sans"] = sans
			}
			ingSpec["tls"] = []object{{"hosts": hosts}}
		case o.TLS != nil:
			ingSpec["tls"] = []object{{"hosts": hosts, "secretName": TLSSecret}}
		}
		objs = append(objs, object{"apiVersion": "networking.k8s.io/v1", "kind": "Ingress",
			"metadata": meta(name, ns, labels(LabelService, name), ingressAnn), "spec": ingSpec})
	}
	// The claims of the environment's datasets and shares, each bound to its
	// PersistentVolume by name.
	claims := map[string]object{}
	for _, name := range s.ServiceNames() {
		for _, v := range s.Services[name].Volumes {
			if v.Share != "" {
				owner, share := v.ShareOf(s.Unit)
				claims[ShareClaim(v.Share)] = claimObject(ShareClaim(v.Share), ns, SharePV(owner, share, ns), labels())
			} else {
				claims[DataClaim(v.Dataset)] = claimObject(DataClaim(v.Dataset), ns, VolumeName(s, o.Environment, v.Dataset), labels())
			}
		}
		if vm := s.Services[name].VM; vm != nil {
			// A VM's disks ask for their whole size: CDI sizes the image it
			// copies in, and the room it unpacks it in, by the claim.
			for vol, v := range s.Services[name].Volumes {
				c := claims[DataClaim(v.Dataset)]
				c["spec"].(object)["resources"] = object{"requests": object{"storage": v.Size}}
				if vol == vm.Disk {
					// The boot disk's claim is a DataVolume's, which KubeVirt
					// waits for: a VM on a plain claim started at once, held
					// the disk, and CDI never copied the image in.
					delete(claims, DataClaim(v.Dataset))
					objs = append(objs, dataVolumeObject(DataClaim(v.Dataset), ns, vm.From, c, labels()))
				}
			}
		}
	}
	for _, c := range sortedKeys(claims) {
		objs = append(objs, claims[c])
	}
	var b strings.Builder
	enc := yaml.NewEncoder(&b)
	enc.SetIndent(2)
	for _, obj := range objs {
		if err := enc.Encode(obj); err != nil {
			return nil, err
		}
	}
	if err := enc.Close(); err != nil {
		return nil, err
	}
	return []byte(b.String()), nil
}

// ingressRules lead hosts to the service called name.
func ingressRules(name string, hosts []string) []object {
	rules := []object{}
	for _, h := range hosts {
		rules = append(rules, object{"host": h, "http": object{"paths": []object{{
			"path": "/", "pathType": "Prefix",
			"backend": object{"service": object{"name": name, "port": object{"name": "http"}}}}}}})
	}
	return rules
}

// address is the hostname to show for a public service of the environment:
// the first at a domain of the unit's own, else below the installation's.
func address(s *stack.Stack, o Options, name string) string {
	if own := o.Domains.Hosts(s, o.Environment, name); len(own) > 0 {
		return own[0]
	}
	return s.ServiceHostname(o.Environment, name) + "." + o.Domain
}

// origins are the addresses of the environment's page, as a browser names
// them in the header Origin.
func origins(s *stack.Stack, o Options) []string {
	var out []string
	for _, h := range o.Domains.Hosts(s, o.Environment, s.Entrypoint) {
		out = append(out, "https://"+h)
	}
	for _, h := range s.Origins(o.Environment) {
		out = append(out, "https://"+h+"."+o.Domain)
	}
	return out
}

// corsObject is the Traefik middleware that lets pages of origins, and no
// others, call a service with the person's sign-in.
func corsObject(name, ns string, origins []string, labels map[string]string) object {
	return object{"apiVersion": "traefik.io/v1alpha1", "kind": "Middleware", "metadata": meta(name, ns, labels, nil),
		"spec": object{"headers": object{
			"accessControlAllowOriginList":  origins,
			"accessControlAllowCredentials": true,
			"accessControlAllowMethods":     []string{"GET", "HEAD", "POST", "PUT", "PATCH", "DELETE"},
			"accessControlAllowHeaders":     []string{"Content-Type", "Last-Event-ID"},
			"accessControlMaxAge":           600,
			"addVaryHeader":                 true,
		}}}
}

// places fills in the placeholders of an environment's addresses in the
// value of a variable: {{url}} and {{host}} are its page's, {{url:NAME}}
// that of its public service NAME, and {{origins}} what a browser on its
// page names itself as, with commas between.
func places(s *stack.Stack, o Options) *strings.Replacer {
	host := address(s, o, s.Entrypoint)
	pairs := []string{"{{url}}", "https://" + host + "/", "{{host}}", host, "{{origins}}", strings.Join(origins(s, o), ",")}
	for _, name := range s.ServiceNames() {
		if h := s.ServiceHostname(o.Environment, name); h != "" {
			pairs = append(pairs, "{{url:"+name+"}}", "https://"+address(s, o, name)+"/")
		}
	}
	return strings.NewReplacer(pairs...)
}

// podOf is the pod of a service's container, as its Deployment runs it
// and a job of it does: its env with the placeholders filled in (and the
// ingress key, if key is set), its volumes, secrets, limits, GPU and
// readiness; and the pod's annotations, which restart it when a stored
// secret changes.
func podOf(s *stack.Stack, o Options, name string, svc stack.Service, key string) (object, map[string]string) {
	var envVars []object
	vars := map[string]string{}
	places := places(s, o)
	for k, v := range svc.Env {
		v = places.Replace(v)
		v = strings.ReplaceAll(v, "{{members}}", strings.Join(o.Members, ","))
		// Kubernetes expands $(NAME) in env values; $$ keeps a $ as it is.
		vars[k] = strings.ReplaceAll(v, "$(", "$$(")
	}
	if key != "" {
		vars[IngressKeyEnv] = key
	}
	for _, k := range sortedKeys(vars) {
		envVars = append(envVars, object{"name": k, "value": vars[k]})
	}

	container := object{"name": name, "image": ImageWith(svc.Image, o.Domain, o.Commit, o.Commits)}
	if len(svc.Command) > 0 {
		// The image's CMD; its ENTRYPOINT, if any, stays.
		container["args"] = literal(svc.Command)
	}
	if len(envVars) > 0 {
		container["env"] = envVars
	}
	var mounts, volumes []object
	for _, vol := range sortedKeys(svc.Volumes) {
		v := svc.Volumes[vol]
		claim := DataClaim(v.Dataset)
		if v.Share != "" {
			claim = ShareClaim(v.Share)
		}
		m := object{"name": "v-" + vol, "mountPath": v.MountPath(vol)}
		if v.Readonly {
			m["readOnly"] = true
		}
		mounts = append(mounts, m)
		volumes = append(volumes, object{"name": "v-" + vol, "persistentVolumeClaim": object{"claimName": claim}})
	}
	annotations := map[string]string{}
	if len(svc.Secrets) > 0 {
		var sources []object
		for _, sec := range svc.Secrets {
			sources = append(sources, object{"secret": object{"name": sec}})
			if st, ok := o.Secrets[sec]; ok {
				annotations["garrison.io/secret-"+sec] = st.Version
			}
		}
		mounts = append(mounts, object{"name": "secrets", "mountPath": "/run/secrets", "readOnly": true})
		volumes = append(volumes, object{"name": "secrets", "projected": object{"sources": sources}})
	}
	if len(mounts) > 0 {
		container["volumeMounts"] = mounts
	}
	limits, gpu := object{}, false
	if svc.Resources.Memory != "" {
		limits["memory"] = svc.Resources.Memory
	}
	for _, d := range svc.Devices {
		if d == "gpu" {
			limits[GPUResource] = 1
			gpu = true
		}
	}
	if len(limits) > 0 {
		container["resources"] = object{"limits": limits}
	}
	if svc.Port > 0 {
		container["ports"] = []object{{"containerPort": svc.Port}}
	}
	if svc.Health != "" {
		// Ready while it answers: the Service, so Traefik, and a
		// rollout wait for it. No liveness probe: one killed slow
		// starters after a reboot.
		container["readinessProbe"] = object{"httpGet": object{"path": svc.Health, "port": svc.Port},
			"periodSeconds": 5, "failureThreshold": 3}
	}
	if svc.Port > 0 && len(svc.Volumes) == 0 {
		// Replaced while the new pod runs already: requests still come to
		// the old one for a moment, until Traefik has heard of it, and are
		// answered, not lost. With volumes it stops before the new one
		// starts, and waiting would only make that longer.
		container["lifecycle"] = object{"preStop": object{"sleep": object{"seconds": 5}}}
	}
	pod := object{
		"initContainers":               []object{WaitForRules(time.Minute, true)},
		"containers":                   []object{container},
		"imagePullSecrets":             []object{{"name": PullSecret}},
		"automountServiceAccountToken": false,
		// No environment variables of every other Service in the namespace.
		"enableServiceLinks": false,
	}
	if len(volumes) > 0 {
		pod["volumes"] = volumes
	}
	if gpu {
		// NVIDIA's runtime gives the container the GPU the device
		// plugin assigned (garrison/platform).
		pod["runtimeClassName"] = GPURuntimeClass
	}
	return pod, annotations
}

// literal keeps a command's words as they are: Kubernetes expands $(NAME)
// in them as in env values, and $$ keeps a $, so a shell's $(cat file)
// reaches the shell.
func literal(words []string) []string {
	out := make([]string, len(words))
	for i, w := range words {
		out[i] = strings.ReplaceAll(w, "$(", "$$(")
	}
	return out
}

// LabelJob names the job a Job runs, in its environment's namespace.
const LabelJob = "garrison.io/job"

// JobName is the Kubernetes Job of a job: job-<name>, made anew at each run.
func JobName(name string) string { return "job-" + name }

// ingressKey is the ingress key a service of the environment gets: the
// environment's, when the service is reached through the sign-in.
func ingressKey(s *stack.Stack, o Options, name string, svc stack.Service) string {
	if s.ServiceHostname(o.Environment, name) != "" && s.Environments[o.Environment].SignedIn() {
		return o.IngressKey
	}
	return ""
}

// Job renders a job of an environment as a Kubernetes Job: in its
// service's container as the Deployment has it (image at the environment's
// commit, env, secrets, volumes, memory), without its GPU, port or
// readiness, running the job's command in place of ENTRYPOINT and CMD,
// with the job's env and secrets besides. A job tries up to tries times
// (Kubernetes waits 10 s, 20 s, 40 s... between), within its deadline, and
// stays an hour after it ended, with its log.
func Job(s *stack.Stack, o Options, name string, j stack.Job, tries int) ([]byte, error) {
	if _, ok := s.Environments[o.Environment]; !ok {
		return nil, fmt.Errorf("stack %s has no environment %q", s.Name, o.Environment)
	}
	if err := s.CheckJob(j); err != nil {
		return nil, fmt.Errorf("job %s: %w", name, err)
	}
	var svc stack.Service
	if j.Service != "" {
		svc = s.Services[j.Service]
	}
	if j.Image != "" {
		svc = stack.Service{Image: j.Image}
	}
	env := map[string]string{}
	maps.Copy(env, svc.Env)
	maps.Copy(env, j.Env)
	svc.Env = env
	secrets := slices.Clone(svc.Secrets)
	for _, sec := range j.Secrets {
		if !slices.Contains(secrets, sec) {
			secrets = append(secrets, sec)
		}
	}
	svc.Secrets = secrets
	key := ""
	if j.Service != "" {
		// Its service's code, so its key too: a job may call the
		// environment's services as people do through Traefik (tests
		// after a deploy).
		key = ingressKey(s, o, j.Service, s.Services[j.Service])
	}
	svc.Devices, svc.Port, svc.Health, svc.Command = nil, 0, "", nil
	pod, annotations := podOf(s, o, "job", svc, key)
	container := pod["containers"].([]object)[0]
	container["command"] = literal(j.Command)
	pod["restartPolicy"] = "Never"
	if wait := waitForNetwork(s); wait != nil {
		pod["initContainers"] = append(pod["initContainers"].([]object), wait)
	}
	ns := Namespace(s, o.Environment)
	labels := map[string]string{LabelUnit: s.Unit, LabelApp: s.Name, LabelEnvironment: o.Environment, LabelJob: name}
	podMeta := object{"labels": labels}
	if len(annotations) > 0 {
		podMeta["annotations"] = annotations
	}
	return yaml.Marshal(object{"apiVersion": "batch/v1", "kind": "Job", "metadata": meta(JobName(name), ns, labels, nil),
		"spec": object{"backoffLimit": max(tries, 1) - 1, "activeDeadlineSeconds": int(j.Deadline().Seconds()),
			"ttlSecondsAfterFinished": 3600, "template": object{"metadata": podMeta, "spec": pod}}})
}

// WaitImage is the image of the init containers that wait (waitForNetwork,
// WaitForRules): the one of garrison/openebs's DaemonSet zfs, so it is on
// every machine and an app starts without the internet.
const WaitImage = "alpine:3.25"

// waitForNetwork is the init container of a job's pod, or nil if no service
// of s has a port: it waits until one of them takes a TCP connection from
// the pod, at most 30 s. k3s lets a new pod through its NetworkPolicies
// only once it has seen the pod's address, a moment after the pod starts,
// and refuses its connections before; a job that connects at once, as a
// migration does, failed, where a service restarts and tries again. Once
// one connection passes, the pod is let in, to every service.
func waitForNetwork(s *stack.Stack) object {
	var targets []string
	for _, name := range s.ServiceNames() {
		if svc := s.Services[name]; svc.Port > 0 && svc.VM == nil {
			targets = append(targets, fmt.Sprintf("%s:%d", name, svc.Port))
		}
	}
	if len(targets) == 0 {
		return nil
	}
	script := `i=0; while [ $i -lt 60 ]; do for t in "$@"; do nc -z -w 1 "${t%:*}" "${t#*:}" && exit 0; done; i=$((i+1)); sleep 0.5; done; exit 0`
	return object{"name": "network", "image": WaitImage, "imagePullPolicy": "IfNotPresent",
		"command":   literal(append([]string{"sh", "-c", script, "wait"}, targets...)),
		"resources": object{"limits": object{"memory": "16Mi"}}}
}

// dataVolumeObject is the CDI DataVolume that makes the claim claim (bound
// to its PersistentVolume by name, as every claim) and fills it once with
// the disk image at url, as disk.img in the volume, where KubeVirt boots it
// from. It stays when the stack goes, as the claims do: a DataVolume made
// again would copy the image over the disk. CDI copies straight into the
// claim, not through a populator: that copied into a claim of its own and
// gave the stack's volume, which a claim named by volumeName keeps, empty.
func dataVolumeObject(name, ns, url string, claim object, labels map[string]string) object {
	spec := claim["spec"].(object)
	return object{"apiVersion": "cdi.kubevirt.io/v1beta1", "kind": "DataVolume",
		"metadata": meta(name, ns, labels, map[string]string{
			"cdi.kubevirt.io/storage.bind.immediate.requested": "true",
			"cdi.kubevirt.io/storage.usePopulator":             "false",
		}),
		"spec": object{"source": object{"http": object{"url": url}},
			"storage": object{"accessModes": spec["accessModes"], "storageClassName": spec["storageClassName"],
				"volumeName": spec["volumeName"], "resources": spec["resources"]}}}
}

// vmObject is the KubeVirt VirtualMachine of a VM service, running unless
// halted (a person stopped it in the app): its disks are its volumes'
// claims, the boot disk first, and cloud-init's user data a NoCloud disk
// after them.
func vmObject(name, ns string, svc stack.Service, labels map[string]string, halted bool) object {
	vm := svc.VM
	memory := svc.Resources.Memory
	if memory == "" {
		memory = stack.VMMemory
	}
	vols := []string{vm.Disk}
	for _, v := range sortedKeys(svc.Volumes) {
		if v != vm.Disk {
			vols = append(vols, v)
		}
	}
	var disks, volumes []object
	for _, v := range vols {
		disks = append(disks, object{"name": v, "disk": object{"bus": "virtio"}})
		claim := DataClaim(svc.Volumes[v].Dataset)
		if v == vm.Disk {
			volumes = append(volumes, object{"name": v, "dataVolume": object{"name": claim}})
		} else {
			volumes = append(volumes, object{"name": v, "persistentVolumeClaim": object{"claimName": claim}})
		}
	}
	userData := vm.UserData
	if userData == "" {
		// A NoCloud disk all the same: without one, cloud images wait for
		// a metadata server before they start (CirrOS 20 times 50 s).
		userData = "#cloud-config\nhostname: " + name + "\n"
	}
	disks = append(disks, object{"name": "cloudinit", "disk": object{"bus": "virtio"}})
	volumes = append(volumes, object{"name": "cloudinit", "cloudInitNoCloud": object{"userData": userData}})
	return object{"apiVersion": "kubevirt.io/v1", "kind": "VirtualMachine", "metadata": meta(name, ns, labels, nil),
		"spec": object{"runStrategy": runStrategy(halted), "template": object{
			"metadata": object{"labels": labels, "annotations": VMPodAnnotations()},
			"spec": object{
				"domain": object{
					"cpu":     object{"cores": vm.Cores()},
					"memory":  object{"guest": memory},
					"devices": object{"disks": disks},
				},
				"volumes": volumes,
			}}}}
}

// VMPodAnnotations returns the annotations a VM's pod (virt-launcher) needs:
// its containers run without containerd's AppArmor profile. They run as
// non-root with no_new_privs, under which AppArmor cannot switch crun's
// profile to containerd's and stacks the two instead
// (cri-containerd.apparmor.d//&crun); containerd's profile lets a process
// signal only its own plain label, so QEMU could not signal its own vCPU
// threads and the VM never started. KVM keeps the guest apart; KubeVirt sets
// no AppArmor profile of its own, and copies these to the pod, where the
// kubelet makes them each container's appArmorProfile.
func VMPodAnnotations() map[string]any {
	return map[string]any{
		"container.apparmor.security.beta.kubernetes.io/compute":           "unconfined",
		"container.apparmor.security.beta.kubernetes.io/guest-console-log": "unconfined",
	}
}

// claimObject is a PersistentVolumeClaim bound to the PersistentVolume pv.
func claimObject(name, ns, pv string, labels map[string]string) object {
	return object{"apiVersion": "v1", "kind": "PersistentVolumeClaim", "metadata": meta(name, ns, labels, nil),
		"spec": object{"accessModes": []string{"ReadWriteOnce"}, "storageClassName": StorageClass, "volumeName": pv,
			"resources": object{"requests": object{"storage": ClaimRequest}}}}
}

// ClaimRequest is what every claim of a volume asks for: the least, so it
// binds its PersistentVolume of any size. A volume's size is its PV's
// capacity and its ZFSVolume's, which the deployer changes (apply); a claim
// could only grow.
const ClaimRequest = "1Mi"

// NamespaceObject is the environment's namespace, labelled with its unit,
// app, environment and stack.
func NamespaceObject(s *stack.Stack, env string) map[string]any {
	l := map[string]string{LabelUnit: s.Unit, LabelApp: s.Name, LabelEnvironment: env, LabelStack: StackName(s, env)}
	return object{"apiVersion": "v1", "kind": "Namespace", "metadata": meta(Namespace(s, env), "", l, nil)}
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}
