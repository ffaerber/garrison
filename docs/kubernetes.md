# Garrison on Kubernetes

Garrison runs on the Kubernetes that Talos Linux brings along ([talos.md](talos.md)). This page explains how Garrison uses Kubernetes, and how what it did on Docker Swarm maps to Kubernetes. It is meant for learning: each section names the files to read.

The platform, the agents' sandboxes and the apps run on Kubernetes; it used to be Docker Swarm. Other machines can join it, for apps and sandboxes (see "More machines"; how to join one: [nodes.md](nodes.md)).

## The pieces

| Kubernetes object | What it is | In Garrison |
| --- | --- | --- |
| **Namespace** | A space for names and rights | `garrison` holds the platform. Units will get one each |
| **Pod** | One or more containers that run together, with one address | Every service of the platform, e.g. the pod of `git`, the Git server |
| **Deployment** | Keeps a number of identical pods running, and replaces them on a change | Most of the platform. `strategy: Recreate` where only one may run at a time (the Git server, Postgres, the deployer) |
| **DaemonSet** | One pod on every machine | node-exporter (metrics) and Alloy (logs) |
| **Service** | A fixed name and address in front of pods, chosen by their labels | `postgres`, `git`, ...: pods reach each other as `<service>` in their namespace, or `<service>.<namespace>.svc.cluster.local` from anywhere |
| **Ingress** | A route from a public hostname to a Service | `git.garrison.<domain>` → `git`. Traefik reads them |
| **ConfigMap** | Files and settings | A stack's config files (`garrison.io/files`, below) |
| **Secret** | Like a ConfigMap, for secrets | The passwords the installer makes, mounted at `/run/secrets/<name>` |
| **ServiceAccount**, **Role**, **ClusterRole**, **…Binding** | Who in the cluster may do what with the Kubernetes API | The deployer may do everything; the gateway only reads pods and logs; Traefik reads Ingresses; Prometheus reads node metrics |
| **NetworkPolicy** | Which pods may reach which | Replaces Swarm's separate networks |
| **RuntimeClass** | Which runtime runs a pod | `gvisor`: the agents' sandboxes, under gVisor's kernel |
| **PersistentVolumeClaim** | A request for storage, which a provisioner fills | Each chat's sandbox workspace, on `local-path` |
| **ValidatingAdmissionPolicy** | Rules (in CEL) the API server checks every object against before accepting it | What a pod in `garrison-sandboxes` must be: a sandbox |

`kubectl` is the command-line client: `kubectl -n garrison get pods`, `kubectl -n garrison logs deploy/git`, `kubectl -n garrison describe pod <name>` (why a pod does not start), `kubectl -n garrison exec -it deploy/postgres -- sh`. With the `kubeconfig` among the keys the installation gave you, it works from any computer on the network.

## A system stack is a manifest

Each repo of `garrison` holds a `kubernetes.yaml`: Kubernetes objects, one YAML document each, separated by `---`. Example: `garrison/postgres/kubernetes.yaml`, which has a ConfigMap, a Service and a Deployment.

The deployer applies it (`control-plane/internal/system`). The installer does the same for the first stacks, with `garrison system DIR`.
1. `${DOMAIN}` and the other `${VAR}`s are filled in. `${CONFIG_HASH}` is a fingerprint of the stack's files. A pod template carries it as the annotation `garrison.io/config-hash`, so a changed config file means a changed template, and Kubernetes replaces the pods.
2. Every object, and every workload's pods, gets the label `garrison.io/stack: <stack>`.
3. A ConfigMap with the annotation `garrison.io/files: a.yml b.yml` gets those files of the repo as its data.
4. `hostPath` volumes below `/garrison/` are ZFS datasets. They are created first, so snapshots and quotas work as before.
5. `kubectl apply --prune --selector garrison.io/stack=<stack>` makes the cluster match the file. What the file no longer has is deleted.

`garrison system -render DIR` prints the result without applying it.

## Traefik and names

Traefik runs on the host's network, on ports 80 and 443 (`garrison/traefik/kubernetes.yaml`, `hostNetwork: true`). People reach it there. So does the host's containerd, which pulls images from `git.garrison.<domain>` (`/etc/hosts` points that name at the machine).

Routes are standard **Ingress** objects. A middleware, such as the login check `sso`, is defined in `garrison/traefik/dynamic.yaml`, and an Ingress names it with the annotation `traefik.ingress.kubernetes.io/router.middlewares: sso@file`. The default certificate comes from the same file.

Inside the cluster, CoreDNS answers every name of the installation (`*.<domain>`) with Traefik's Service. That is the `coredns-custom` ConfigMap that `install.sh` writes. So pods use the same URLs as people: Keycloak at `https://keycloak.garrison.<domain>` for everyone.

## Secrets

The installer makes one Secret per secret, holding one key of the same name: `kubectl -n garrison create secret generic postgres-password --from-file=postgres-password=...`.

A pod mounts the ones it needs in a single **projected** volume at `/run/secrets`, so programs keep the paths they had on Swarm. There is one trap: Kubernetes mounts a pod's API token at `/var/run/secrets/kubernetes.io/serviceaccount`, and `/var/run` is `/run`, which is read-only inside our volume.
- A pod that does not use the API sets `automountServiceAccountToken: false`.
- A pod that does (Traefik, the deployer, the gateway) gets its token inside the same projected volume (`serviceAccountToken`, `kube-root-ca.crt`).

Images of `garrison/*` are in the registry beside the Git server (`git.garrison.<domain>/v2/`), which only signed-in accounts read. Pods pull them with the Secret `registry-pull` (`imagePullSecrets`), the token of an account that may only read images (`installer/git.sh`).

## Metrics and logs

- The kubelet on each machine measures every container. Prometheus scrapes it through the API server: the job `kubelet` in `garrison/prometheus/prometheus.yml`.
- Those metrics name only `namespace`, `pod` and `container`. The deployer exports `garrison_pod_info{namespace, pod, unit, stack, service}` (`control-plane/internal/health`), and queries join with it: `... * on (namespace, pod) group_left (stack, service) garrison_pod_info`. The dashboards and the gateway's `service_usage` do so.
- The deployer's health metrics (`garrison_service_replicas_desired`, `_running`, `_failed_tasks`) come from the Kubernetes API, so the alerts stay as they were.
- Alloy, one per machine, ships pod logs to Loki with the labels `namespace`, `stack`, `service`, `pod` and `container` (`garrison/loki/config.alloy`).

## The agents' sandboxes

Each chat with an agent runs in a pod of its own in the namespace `garrison-sandboxes`, which the agent service starts (`control-plane/internal/sandbox/kube.go`):
- **Runtime:** `runtimeClassName: gvisor`. containerd knows gVisor as the runtime `runsc`, which Talos's gVisor extension adds. The agent is root inside gVisor's kernel, so it can install what a task needs.
- **Workspace:** a PersistentVolumeClaim named like the pod, on `local-path` storage, which the installer sets up below `/var`. It stays when the pod goes, idle or replaced.
- **Talking to Pi:** Pi's RPC goes over the container's stdin and stdout. The pod has `stdin: true`, and the agent service runs `kubectl attach --stdin` to it.
- **No zombies:** `shareProcessNamespace: true` makes the pod's pause process PID 1, which reaps what Pi leaves behind, as Docker's init did.
- **Labels:** values such as `todo/developer` are not valid label values. Labels get `todo_developer`; annotations keep the real values.

Who may do what (`garrison/platform/kubernetes.yaml`):
- **Role `agents`:** the agent service may create, attach to and delete pods and claims there, and nothing else.
- **ValidatingAdmissionPolicy `garrison-sandboxes`:** the API server refuses any pod there that is not a sandbox. It must have the sandbox image, gVisor, one container, no privileges, no host network or processes, a memory limit of at most 4Gi (an agent's `agent.yaml` may ask for up to that, `memory`; the default is 1Gi) and no API token, and it may mount only its own claim and its unit's media library. This takes the place of the sandbox guard, which checked Docker containers the same way.
- **NetworkPolicy `sandboxes`:** a sandbox reaches the cluster's DNS and the agent service's LLM, tools and internet proxy (ports 8071 and 8072), nothing else. Nothing reaches a sandbox.

The image is large (Go, Node); the scout's and the designer's own, on top of it, are larger (Chromium, ffmpeg). The DaemonSet `sandbox-image` keeps it on every machine, so a chat's first message does not wait minutes for a pull. The deployer exports `garrison_sandbox_info{pod, agent, person, chat}`, which the Agents dashboard joins with the kubelet's metrics.

## Apps

A unit's stack file (`<unit>/config/stacks/<name>.yaml`) stays as it was. The deployer renders it for Kubernetes (`control-plane/internal/render/kubernetes.go`; whole examples in `render/testdata/*.kubernetes.yaml`):
- **A namespace per environment:** `app-<unit>-<name>`: `app-todo-web`, `app-todo-dev-web`, `app-todo-pr-7-web` for the stack `web` of the unit `todo`. Its services reach each other by their own names, as on a network of their own. The NetworkPolicy `stack` admits only the namespace's own pods, and the main machine's address on the pod network, from which Traefik, on that machine's host network, reaches pods on other machines.
- **What an app reaches:** its own pods, the internet, and Garrison's and the apps' addresses (Traefik). Not the home's network, nor the machines' other ports (Kubernetes, Talos): someone who takes over an app cannot go on to the router or a camera from there. The NetworkPolicy `outgoing` says so (`render/network.go`). A root admin allows an app a device in `network/home.yaml` of `garrison/config`, where no unit and no agent of its own can:

  ```yaml
  home:
    - app: house/homeassistant        # <unit>/<app>, its main environment only
      to: [192.168.1.40, "192.168.1.41:1883", 192.168.1.32/28]
      why: reads the heating and the plugs
  ```

  An address, one port of it, or a range of at most 256 addresses; a machine of Garrison is never among them. It holds within a sync, without a deploy (`gitops/network.go`). `dev` and previews get none of it, as they run code nobody merged. Builds, and the steps of a Dockerfile in BuildKit, run the apps' code too and reach the internet, not the home.

  The machine's filter takes up a new pod only about two seconds after it starts, longer while the machine boots, and lets everything out until then. So the init container `rules` comes first in every app's, job's and build's pod and waits until the rules hold (`render.WaitForRules`); without them, an app starts after a minute all the same, and a build fails after ten. VMs do not wait: they boot longer than that.
- **Per service:** a Deployment, a headless Service of the same name, and for a routed service an Ingress for its hostname. A service with volumes is `strategy: Recreate`, so two pods never share its data. One without volumes is replaced while the old pod still answers: that one stays 5 seconds longer (`preStop`), until Traefik has heard of the new one, so no request is lost. The platform's services that answer the browser do the same.
- **Data:** a volume is a ZFS dataset `garrison/ns/<unit>/stacks/<name>/<name>.<unit>.<dataset>`, through OpenEBS ZFS LocalPV on the machine that holds the environment (see "More machines"); the pod mounts the claim `data-<dataset>`. Before a redeploy, the deployer scales the environment to nothing, snapshots its datasets on their machine, and applies (`apply/snapshots.go`).
- **Secrets:** a Secret per secret in the namespace, generated once, or the stored value for `main` with its version on the pods, so a new version restarts them. When an app is removed, the deployer deletes what it applied and keeps the namespace with its Secrets: the kept data still needs its password when the app comes back.
- **Private environments:** the Ingress names the login check and a Middleware of its own, which adds the environment's ingress key (`garrison/platform/contracts/README.md`).
- **Images** come from the registry with a copy of `registry-pull` in each namespace.
- **Names:** an environment is named after its address, `<name>.<unit>` (`web.todo`, `dev-web.todo`): its label `garrison.io/stack`, its volumes, its hostname claims. The alerts, the feed and the gateway's tools call an app's service `<stack>_<service>`, as on Swarm: `web.todo_web` is the Deployment `web` in `app-todo-web`.
- **Addresses and certificates:** an app answers at `https://<name>.<unit>.<domain>`. The app `web` answers on main at `https://<unit>.<domain>` as well. Garrison's own pages are at `garrison.<domain>` (the dashboard) and `<page>.garrison.<domain>`, both in the installation's own certificate. One wildcard covers one level of names only, so the installation has a CA of its own (`/etc/garrison/ca`, made by `install.sh`), which every part of it trusts (`tls.crt` is the domain's certificate followed by the CA's; the machine's trust store holds the CA). The deployer signs a certificate per unit with it, for `<unit>.<domain>` and `*.<unit>.<domain>`, kept in its work directory and made again 30 days before it ends; each environment's namespace gets it as the Secret `unit-tls`, and each Ingress names it for its host, so Traefik serves it there. An installation from before the CA gets one when the installer runs again, with a new certificate for its domain.

## Builds

- **A build is a pod** in the namespace `garrison-builds` (`control-plane/internal/runner/pods.go`). Kubernetes runs a pod's init containers one after another and stops at the first that fails, which is what a build's steps want: all but the last are init containers, and an `emptyDir` is the folder they share. The runner reads each one's output as it runs and removes the pod.
- **BuildKit** (`garrison/buildkit`) turns Dockerfiles into images. It is the one privileged pod of the builds, in the namespace `garrison`; a NetworkPolicy lets only builds reach it. The Service of type ExternalName in `garrison-builds` gives it the name the build files know, `garrison-buildkit`.
- **Images before pods:** the Git server and its registry run the control plane's image, from the registry they serve. The deployer has the machine fetch a new one first, by a pod that runs it for a moment (`garrison.io/fetch-first`, `internal/system`), as their pods stop before new ones start.

Garrison uses no Docker. The tests' machines have one, for the tests.

## Traps found

- **Single names went to the machine's DNS server.** A lookup of `git` or `db` tries the search domains, and for an address the name lacks (IPv6) goes on to `git.` itself, which CoreDNS forwarded to the machine's server; in the test VMs that server never answered, and each such lookup waited five seconds, thousands an hour. CoreDNS now answers single names itself (`template` in its Corefile, `install.sh`), with `fallthrough`: without it, `template` answers every other name SERVFAIL, the cluster's own included, and the sign-in broke at once.
- **A reboot is no failure.** Every container of a machine that went down ends with the reason `Unknown` (exit code 255); counted as failures, a pod with five containers raised ServiceFailing after every boot. The deployer's health counts only ends in an error of the container's own (`health.failedEnd`).
- **A StatefulSet does not replace a pod that never became ready** when its template changes: it waits for it. One pod on a host directory needs no StatefulSet. Postgres is a Deployment with `strategy: Recreate`.
- **The service-account token and `/run/secrets`:** see Secrets above.
- **A pull secret works only in its own namespace.** The sandboxes' namespace needs its own copy of `registry-pull` (`installer/git.sh`).
- **On the host's network, every port is on the machine's address.** Traefik's metrics port 8082 was open to the world. Its router `metrics` (`garrison/traefik/dynamic.yaml`) answers only the pod network, 10.42.0.0/16.
- **Deleting a namespace deletes its Secrets.** See Apps above.
- **`kubectl run -i` loses the output of a short command**, which may end before kubectl attaches. The tests read a finished pod's log instead (`image_pod` in `test/e2e/lib.sh`).

## More machines

Other machines join as workers with a ZFS pool of their own (`installer/talos/install.sh --join`; the deployer makes the pool, `apply.JoinPool`). App data moves to **OpenEBS ZFS LocalPV** (`zfs.csi.openebs.io`): a `ZFSVolume` object names a dataset and its machine, the agent of OpenEBS on that machine creates the dataset, and the PersistentVolume's node affinity sends the pods there.

What a spike on two VMs found (OpenEBS ZFS LocalPV 2.11.2):
- **Static volumes keep Garrison's layout.** A ZFSVolume's dataset is `<poolName>/<its name>`, and `poolName` may be a dataset deep in the pool, such as `garrison/ns/<unit>/stacks/<stack>`. OpenEBS does not create that parent: whoever writes the ZFSVolume creates it first. Names are unique among ZFSVolumes, so a volume is named `<name>.<unit>.<volume>`, after the environment's address.
- **Its size is a quota:** `capacity` becomes the dataset's `quota`. Its `mountpoint` is `legacy`: the dataset is mounted only where a pod uses it.
- **A share is one ZFSVolume with `shared: "yes"`**, and a PersistentVolume of its own (the same `volumeHandle`) in each namespace that mounts it. Without `shared`, the second mount fails with "device already mounted".
- **Snapshots are mounted by themselves.** ZFS's hidden `.zfs/snapshot/<name>` stays empty, without an error, inside a pod and on a machine without a `mount` program (Talos): the kernel has one mounted on demand by the machine's own. A restore reading it would copy emptiness over the data. So `apply/snapshots.go` mounts `<dataset>@<snapshot>` read-only beside the dataset, which works or fails, and both on the machine that holds the data.
- **Traefik and NetworkPolicies across machines.** On one machine the host's traffic to its pods always passes. To a pod on another machine it arrives from the main machine's flannel address, the first address of its pod range (`10.42.0.0` for `10.42.0.0/24`), which a policy must admit as an `ipBlock`.
- **Images:** the joined machine pulls the installation's images from the main machine's registry, whose name and CA are in its Talos configuration (`installer/talos/config.py`).

How the deployer uses it (`control-plane/internal/apply/volumes.go`, `nodes.go`):
- **Volumes are static.** For each of an environment's volumes the deployer creates its parent dataset, a `ZFSVolume` (`<stack>.<dataset>`, in the namespace `garrison`), and a PersistentVolume bound to the claim `data-<dataset>` that the rendered stack holds. A share is one shared ZFSVolume `<unit>.shares.<share>` with a PV per namespace that mounts it; the media share's claim in `garrison-sandboxes` is `media-<unit>`.
- **Which machine:** the machine of the environment's existing volumes; otherwise that of a share it mounts; otherwise the one whose pool has the most free space (OpenEBS's `ZFSNode`s). Its volumes then stay there. If its volumes and the shares it mounts are on different machines, the deploy fails before anything changes, naming each and its machine: a pod would wait forever for a volume its machine does not have. The approval check (`garrison/approval`) asks the same of every stack a config pull request changes, so such a change fails its check before anyone merges it.
- **Sizes** live on the ZFSVolume and the PV. A changed size is set there and as the dataset's quota, larger or smaller; claims ask for 1Mi, since Kubernetes never lets a claim shrink.
- **Commands on data** (`zfs`, `rsync`, `mount`) run on the data's machine, through the privileged DaemonSet `zfs` there: `kubectl exec` into its pod, which has them, with ZFS's own by `nsenter` from the machine (`apply.NodeExec`). The deployer itself has no privileges.
- **The platform stays on the main machine:** `garrison system` gives every Deployment and StatefulSet of `garrison/*` the node selector `node-role.kubernetes.io/control-plane`. DaemonSets run everywhere.
- **A dataset from before OpenEBS** is adopted at the next deploy: renamed to its volume's name, its mountpoint made legacy, its size set as quota.

Traps found:
- **`"yes"` loses its quotes.** `garrison system` re-encodes manifests with yaml.v3 (YAML 1.2), which writes `yes` and `no` bare; kubectl reads YAML 1.1, where they are booleans, so OpenEBS's CRDs allowed `true`/`false` and refused a shared volume. Such strings stay quoted (`system.plain`).
- **A claim cannot shrink**, and OpenEBS changes a dataset's size only through its claim: see Sizes above.

## Still to move

- **Moving an app's data to another machine** is by hand for now (`zfs send | zfs recv`, [nodes.md](nodes.md), Limits).
