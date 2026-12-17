# Releases

How a new version of Garrison reaches a machine where Garrison is installed, and what happens to the changes its people made there.

## Two places to change Garrison

- **On an installed machine.** Every system stack is a repo of the unit `garrison` in that machine's Git server (`garrison/grafana`, `garrison/control-plane`, ...), and the deployer makes the machine match each repo's `main`. A root admin changes a Grafana dashboard, an alert or the front end there, by pull request like any other change; an agent may propose it. Merged, it is deployed: a stack's manifests at once, the control plane's code after its build (`.garrison/build.yaml`). Such a change stays on that machine.
- **In this repository.** What every installation should get is changed here, tested (`test/vm/steps.sh --full`), merged into `main` and released.

A dashboard edited in Grafana's own editor is not in Git: the deployer puts the dashboard back as Git has it. Export its JSON into `garrison/grafana` to keep it.

## A release

A release is a version tag on `main` (`v0.14.0`) after the full tier passed, with two files attached:

- `repos.tar.gz`: the contents of every `garrison/*` repo, one directory each, assembled as the installer assembles them (`installer/release.sh`; the control plane's by `installer/control-plane-tree.sh`).
- `release.json`: `{"version": "v0.14.0", "sha256": "<of repos.tar.gz>"}`.

Before tagging, the walkthrough's pictures are made again from that full tier's browser test, so the pages on GitHub show the version released (docs/walkthrough/README.md):

```
python3 docs/walkthrough/make.py # bin/ui-shots/ui -> docs/walkthrough/img/, committed with the release
make release VERSION=v0.14.0     # bin/release/v0.14.0/: repos.tar.gz, release.json
gh release create v0.14.0 bin/release/v0.14.0/* --notes-file NOTES.md
```

## How an installation takes it

Where releases come from is one line in `garrison/config`, `releases.yaml`:

```yaml
from: https://github.com/<owner>/garrison/releases
```

Any web server laid out the same way does: `<from>/latest/download/release.json` and `<from>/download/<version>/repos.tar.gz`. Without the file, nothing is checked.

1. **The deployer looks** at start and every 6 hours. A version newer than the newest tag of `garrison/control-plane` is fetched, and `repos.tar.gz` checked against its `sha256`.
2. **Each `garrison/*` repo has a branch `upstream`** holding Garrison as released, without the machine's own changes: the installer makes it with `main`, which stays the default branch. Units' repos have none. The deployer commits the release's directory of each repo onto `upstream` ("Garrison v0.14.0"), keeping the image tags the repo's build set, and tags `garrison/control-plane` with the version. A repo new in the release is created.
3. **A pull request from `upstream` into `main`** in each repo that changed, titled "Garrison v0.14.0". The Git server merges the release into the machine's own history, so a dashboard changed there stays; where both changed the same lines, the pull request shows the conflict, to be resolved there. A later release before this one is merged moves the same pull request on.
4. **A root admin approves and merges**, in the app. The feed tells of the release and of each pull request. Merged, the deployer deploys as for any change, with a ZFS snapshot of the apps' data before; the control plane is built first. Reverting the merge goes back.

What only the installer does is not in Git and stays as installed: the host's packages, k3s, ZFS, gVisor, AppArmor (`installer/node.sh`). A release that needs it says so in its notes: run `sudo ./install.sh` again from that version. With the install image (appliance.md) the machine's system becomes a release too.

## Not yet

- A stack dropped from a release stays on the machine until a root admin deletes its repo.
- No signature: a release is trusted by its address (HTTPS) and its checksum.
- One approval per repo, not one for the whole release.
