#!/usr/bin/env bash
# The end-to-end test as a tree of steps on Incus VMs (test/vm/vm.sh; set
# up once with test/vm/setup-incus.sh). A fixture is a
# state that scenarios start from (Garrison installed, a unit with its
# app deployed): green, it is saved as a VM snapshot. A scenario is a test
# that starts from its fixture: it runs in a clone of the fixture's VM, which
# is thrown away when it passes and kept, stopped, when it fails. So a change
# reruns only the fixtures and scenarios it affects, a failure in one does not
# stop the others, and up to JOBS VMs run at once.
#
#   test/vm/steps.sh               the quick tier (QUICK, below): the platform
#                                  without agents, about 35 minutes
#   test/vm/steps.sh --full        the evals and every scenario that is not
#                                  green yet (for main)
#   test/vm/steps.sh --boot        the boot tier (BOOT, below): the system as
#                                  installed, no unit, and an agent at work
#                                  in a VM of its own; about 20 minutes
#   test/vm/steps.sh --dev         the dev tier (DEV, below), for the branch dev:
#                                  the agents' evals (test/evals.sh, a minute,
#                                  no VM) and the quick tier
#   test/vm/steps.sh routines media  only these, and the fixtures they start from
#   test/vm/steps.sh --ui chats    also looks at the app's pages where a
#                                  scenario says what it should show (see in
#                                  test/e2e/lib.sh); green steps stay green,
#                                  so name the ones to look at
#   test/vm/steps.sh --from login  rerun from `login`: it and all that grows from it
#   test/vm/steps.sh --list        the tree, and what is green, valid or stale
#   test/vm/steps.sh --clean       delete the VMs, their snapshots and the green marks
#   test/vm/steps.sh --play [FIXTURE]  yours to try in the browser: the fixture
#                                  (models, deploy or team; models by default:
#                                  installed, models set up, no units), built
#                                  if stale, reset to its snapshot and booted,
#                                  with *.<domain> pointing at it. Later runs
#                                  leave it running, and refuse what would
#                                  reset it until you stop playing
#   test/vm/steps.sh --play off    stop playing: its VM stops, and runs may
#                                  use it again
#   JOBS=4 test/vm/steps.sh        at most 4 VMs at once (default 2, fewer
#                                  when memory is short, see FREE_GB)
#   FREE_GB=12 test/vm/steps.sh    a VM boots only while the host has this
#                                  much memory available (default 10),
#                                  besides what the running VMs may still take
#   SCENARIO_GB=6 test/vm/steps.sh a scenario's VM's memory (default 8, as
#                                  a fixture's)
#
# This computer's own settings come from .env (git ignores it; see
# .env.example), or the environment:
#   PROVIDERS="gpu-box=http://10.0.0.5:11435/v1 ollama-cloud=https://ollama.com/v1"
#                                  the AI providers the setup adds after the
#                                  install, name=url; a provider's key is
#                                  <NAME>_API_KEY (upper case, - as _), e.g.
#                                  OLLAMA_CLOUD_API_KEY; without PROVIDERS,
#                                  Ollama on this computer (LOCAL_MODEL)
#   DEFAULT_MODEL=gpu-box/qwen3.8-27b   the default model the setup chooses
#   AGENT_MODELS="coder=ollama-cloud/glm-5.3"
#                                  agents on a model of their own, chosen on
#                                  the Models page in the models fixture
#   COMFYUI_URL=http://10.0.0.6:8188   a real ComfyUI for media and animalfacts;
#                                  without it, one on this computer with a GPU,
#                                  else a fake one
#   TTS_URL=http://10.0.0.6:8880   a text-to-speech service (Kokoro) for
#                                  animalfacts and voice; without it, one on
#                                  this computer's port 8880
#   STT_URL=http://10.0.0.6:9000   a speech-to-text service (Whisper ASR
#                                  web service) for voice; without it, one on
#                                  this computer's port 9000
#
# The scenarios that talk to a real LLM (agents, media, animalfacts, journey,
# research, ui, people, deploy, as the agents write its app, and what grows
# from it) use the providers of PROVIDERS. The quick tier's deploy does too.
#
# A fixture's snapshot, or a scenario's green mark (bin/green/<step>), is
# valid while the files its step depends on, and those of every step on its
# way from base, are unchanged: each records a fingerprint of them. Starting
# from a snapshot boots the VM, so every step also tests a restart.
#
# After a green run, this computer's DNS points at the VM with the apps
# (test/vm/dns.sh) and Keycloak opens in the browser. OPEN=0 skips that.
set -euo pipefail

VM=${VM:-garrison-k3s}
BASE_VM=$VM   # VM changes to the VM of each job; names come from this
ROOT=$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)
ANSWERS=${ANSWERS:-test/answers/selfsigned.env}
JOBS=${JOBS:-2}
FREE_GB=${FREE_GB:-10}   # memory a VM waits for before it boots: its 8G and a margin
SCENARIO_GB=${SCENARIO_GB:-8}   # a scenario's VM: its guest used under 4G
# until KubeVirt and CDI came, which take 0.9 GiB more doing nothing; in 6G
# the agents' scenarios then ran out of memory (Postgres, Keycloak killed;
# the Kubernetes API too slow for KubeVirt's own leader elections).
# HEAVY scenarios run alone, one after another: no other VM of ours runs
# beside one (start_vm). Theirs are the agents' sandboxes and browsers, the
# designer's videos, an agent's VM; two at once ran short on the host.
HEAVY=" agents ui live updates sysupdate iso stories change chats leaving threads people commander guided media research autonomy animalfacts vmwork faults soak crowd late rights longchat incident rotation smallbiz club "
# Scenarios that need more than SCENARIO_GB, by name in GB: none at 8.
# The largest: animalfacts' designer cuts videos in a sandbox of 4 GiB,
# and vmwork's agent starts a VM of 2 GiB beside the platform's pods.
declare -A SCENARIO_MEM=()
cd "$ROOT"

# The tree. Fixtures [F] are saved as snapshots; the others are scenarios.
#
#   1 base [F] - 2 install [F] - 3 login [F] -+- 4.1 platform
#                                             +- 4.2 crud
#                                             +- 4.3 ui
#                                             +- 4.6 releases
#                                             +- 4.7 iso
#                                             +- 4.8 webapp
#                                             +- 4.9 rollback
#                                             +- 4.4 models [F] -+- 5.1 media
#                                                                +- 5.7 animalfacts
#                                                                +- 5.8 agents
#                                                                +- 5.21 sysupdate
#                                                                +- 4.5 deploy [F] -+- 5.2 journey
#                                                                                   +- 5.3 people
#                                                                                   +- 5.5 nodes
#                                                                                   +- 5.6 research
#                                                                                   +- 5.9 transfer
#                                                                                   +- 5.14 pools
#                                                                                   +- 5.15 rename
#                                                                                   +- 5.16 letsencrypt
#                                                                                   +- 5.17 signup
#                                                                                   +- 5.18 live
#                                                                                   +- 5.19 updates
#                                                                                   +- 5.20 cve
#                                                                                   +- 5.4 team [F] -+- 6.1 roles
#                                                                                                    +- 6.2 change
#                                                                                                    +- 6.3 marketing
#                                                                                                    +- 6.4 routines
#                                                                                                    +- 6.5 commander
#                                                                                                    +- 6.6 operator
#                                                                                                    +- 6.7 leaving
#                                                                                                    +- 6.8 guided
#                                                                                                    +- 6.9 threads
#                                                                                                    +- 6.10 invites
#                                                                                                    +- 6.11 stories
#                                                                                                    +- 6.12 autonomy
#                                                                                                    +- 6.13 crew
#                                                                                                    +- 6.14 chats
#                                                                                                    +- 6.15 voice
#                                                                                                    +- 6.16 faults
#                                                                                                    +- 6.17 soak
#                                                                                                    +- 6.18 crowd
#                                                                                                    +- 6.19 late
#                                                                                                    +- 6.20 rights
#                                                                                                    +- 6.21 longchat
#                                                                                                    +- 6.22 incident
#                                                                                                    +- 6.23 rotation
#                                                                                                    +- 6.24 smallbiz
#                                                                                                    +- 6.25 club
#                                                                                                    +- 6.26 jobs
#
# deploy: the unit todo with its app, which its agents wrote and deployed
# as alice asked (test/apps/todo.md), alice its only person.
# team: carol an admin, bob a member, and the agents the scenarios share.
# Each scenario is test/e2e/scenarios/<name>.sh (see docs/scenarios.md).
# The trunk (base, install, login) lives in $VM; every other fixture and
# scenario in a VM of its own, $VM-<step>, cloned from its parent's.
STEPS=(base install login platform crud ui releases iso webapp rollback models media animalfacts agents onboarding vmwork sysupdate deploy cve pools rename letsencrypt signup live updates journey people nodes research transfer vms team roles change marketing routines commander operator leaving guided threads invites stories autonomy crew chats voice faults soak crowd late rights longchat incident rotation smallbiz club jobs reboot)
declare -A PARENT=([base]="" [install]=base [login]=install [platform]=login [crud]=login [ui]=login [releases]=login [iso]=login [webapp]=login [rollback]=login
  [models]=login [media]=models [animalfacts]=models [agents]=models [onboarding]=models [vmwork]=models [sysupdate]=models [deploy]=models [journey]=deploy [people]=deploy [nodes]=deploy [research]=deploy [transfer]=deploy [vms]=deploy [pools]=deploy [rename]=deploy [letsencrypt]=deploy [signup]=deploy [live]=deploy [updates]=deploy [cve]=deploy [team]=deploy [reboot]=deploy
  [roles]=team [change]=team [marketing]=team [routines]=team [commander]=team [operator]=team [leaving]=team [guided]=team [threads]=team [invites]=team [stories]=team [autonomy]=team [crew]=team [chats]=team [voice]=team [faults]=team [soak]=team [crowd]=team [late]=team [rights]=team [longchat]=team [incident]=team [rotation]=team [smallbiz]=team [club]=team [jobs]=team)
declare -A NUMBER=([base]=1 [install]=2 [login]=3 [platform]=4.1 [crud]=4.2 [ui]=4.3 [releases]=4.6 [iso]=4.7 [webapp]=4.8 [rollback]=4.9
  [models]=4.4 [media]=5.1 [animalfacts]=5.7 [agents]=5.8 [onboarding]=5.11 [vmwork]=5.13 [deploy]=4.5 [journey]=5.2 [people]=5.3 [nodes]=5.5 [research]=5.6 [transfer]=5.9 [vms]=5.12 [pools]=5.14 [rename]=5.15 [letsencrypt]=5.16 [signup]=5.17 [live]=5.18 [updates]=5.19 [cve]=5.20 [sysupdate]=5.21 [team]=5.4 [reboot]=5.10
  [roles]=6.1 [change]=6.2 [marketing]=6.3 [routines]=6.4 [commander]=6.5 [operator]=6.6 [leaving]=6.7 [guided]=6.8 [threads]=6.9 [invites]=6.10 [stories]=6.11 [autonomy]=6.12 [crew]=6.13 [chats]=6.14 [voice]=6.15 [faults]=6.16 [soak]=6.17 [crowd]=6.18 [late]=6.19 [rights]=6.20 [longchat]=6.21 [incident]=6.22 [rotation]=6.23 [smallbiz]=6.24 [club]=6.25 [jobs]=6.26)
FIXTURES=" base install login models deploy team "
# The quick tier: the platform, from install to an app of a unit's own
# deployed (the fixture deploy, with its checks: its agents write the app,
# so it talks to the LLM), for a change that needs a quick answer. Every other scenario is in the full tier only.
QUICK=" platform crud deploy "
# The dev tier (--dev), for the branch dev: the agents' evals, which check
# what they decide in a minute (test/evals.sh), and the quick tier, which
# checks the platform; every scenario with the agents is the full tier's,
# on main.
DEV=" platform crud deploy "
# The boot tier (--boot): the trunk alone, install (with its own checks:
# the Git server, Keycloak, the deployer, the agent service), login and models, no
# unit and no app, and on it vmwork, the operator starting a VM, working in
# it and throwing it away. No evals. For a change to the base of the system.
BOOT=" vmwork "
TRUNK=" base install login "

# server_setting NAME: NAME from the environment, else from this checkout's
# .env (which git ignores: a LAN's addresses stay out of the repo).
server_setting() {
  local v=${!1:-}
  [ -n "$v" ] || [ ! -f "$ROOT/.env" ] || v=$(sed -n "s/^$1=//p" "$ROOT/.env" | tr -d '"'"'"'\r' | head -n1)
  echo "$v"
}
# The AI providers the setup adds, name=url, and the default model. GATEWAY
# in a URL is this computer as the VM reaches it.
LOCAL_MODEL=${LOCAL_MODEL:-qwen3.8-64k:latest}
PROVIDERS=$(server_setting PROVIDERS)
DEFAULT_MODEL=$(server_setting DEFAULT_MODEL)
if [ -z "$PROVIDERS" ]; then
  PROVIDERS="local=http://GATEWAY:11434/v1"
  DEFAULT_MODEL=${DEFAULT_MODEL:-local/$LOCAL_MODEL}
fi
for p in $PROVIDERS; do
  [[ $p =~ ^[a-z0-9]+(-[a-z0-9]+)*=https?://[^[:space:]]+$ ]] || { echo "PROVIDERS: name=url, separated by spaces; not $p" >&2; exit 2; }
done
[[ " $PROVIDERS" == *" ${DEFAULT_MODEL%%/*}="* ]] && [[ $DEFAULT_MODEL == */* ]] ||
  { echo "DEFAULT_MODEL must be <provider>/<model> of a provider in PROVIDERS, not '$DEFAULT_MODEL'" >&2; exit 2; }
# Agents on a model of their own, e.g. "coder=ollama-cloud/glm-5.3": agent=provider/model, spaces between.
AGENT_MODELS=$(server_setting AGENT_MODELS)
[[ $AGENT_MODELS =~ ^[a-z0-9=/:._\ -]*$ ]] || { echo "AGENT_MODELS: agent=provider/model, separated by spaces" >&2; exit 2; }
for a in $AGENT_MODELS; do
  m=${a#*=}
  [[ " $PROVIDERS" == *" ${m%%/*}="* ]] || { echo "AGENT_MODELS: $a names no provider of PROVIDERS" >&2; exit 2; }
done
# provider_key NAME: the key of a provider, <NAME>_API_KEY (OLLAMA_API_KEY also
# for ollama-cloud, as before); "" for one that needs none.
provider_key() {
  local var k
  var=$(tr 'a-z-' 'A-Z_' <<<"$1")_API_KEY
  k=$(server_setting "$var")
  [ -n "$k" ] || [ "$1" != ollama-cloud ] || k=$(server_setting OLLAMA_API_KEY)
  echo "$k"
}
# ComfyUI and the text-to-speech service, as the VM reaches them: from .env,
# else the ones on this computer when they answer (ComfyUI with a GPU), at
# the VM's gateway; without ComfyUI, a fake one, and without speech no
# animalfacts, and without both speech services no voice.
host_has() { curl -sf --max-time 5 "$1" 2>/dev/null | grep -q "$2"; }
COMFYUI_URL=$(server_setting COMFYUI_URL)
[ -n "$COMFYUI_URL" ] || ! host_has http://localhost:8188/system_stats '"type": "cuda"' || COMFYUI_URL=http://GATEWAY:8188
TTS_URL=$(server_setting TTS_URL)
[ -n "$TTS_URL" ] || ! host_has http://localhost:8880/v1/voices voices || TTS_URL=http://GATEWAY:8880
STT_URL=$(server_setting STT_URL)
[ -n "$STT_URL" ] || ! host_has http://localhost:9000/health loaded || STT_URL=http://GATEWAY:9000

# Files each step depends on, besides this script's own definition of the
# step: its scenario file, and what every scenario shares.
inputs() {
  local shared="test/e2e/smoke.sh test/e2e/lib.sh test/e2e/ready.sh test/e2e/scenarios/$1.sh"
  case $1 in
    base)     echo test/vm/nvme.sh ;;
    iso)      echo "$shared" install.sh installer garrison control-plane schemas templates files sandbox ui go.mod go.sum host test/answers/iso.env ;;
    install)  echo install.sh installer garrison control-plane schemas templates files sandbox ui go.mod go.sum host "$ANSWERS" test/e2e/add-test-users.sh test/e2e/scenarios/setup.sh test/e2e/lib.sh ;;
    login)    echo "$shared" test/e2e/scenarios/system.sh ;;
    platform) echo "$shared" test/e2e/stacks ;;
    webapp)   echo "$shared" templates/app installer/push-repo.sh ;;
    deploy)   echo "$shared" templates/app test/apps/todo.md test/e2e/apps/quotes installer/push-repo.sh ;;
    live)     echo "$shared" test/apps test/ui/Dockerfile test/ui/run.sh test/ui/lib.py test/ui/live.py test/ui/live_ready.py ;;
    ui)       echo "$shared" test/apps test/ui/Dockerfile test/ui/run.sh test/ui/lib.py "test/ui/$1.py" ;;
    people|guided|threads|invites|stories|autonomy|voice)
              echo "$shared" test/ui/Dockerfile test/ui/run.sh test/ui/lib.py "test/ui/$1.py" ;;
    media|animalfacts)
              echo "$shared" test/e2e/media templates/unit-config/README.md ;;
    nodes)    echo "$shared" installer/join.sh installer/node.sh host/hosts.sh ;;
    research) echo "$shared" templates/app/topic templates/garrison-config/chains ;;
    updates)  echo "$shared" templates/app/web templates/garrison-config/chains ;;
    sysupdate) echo "$shared" templates/garrison-config/chains garrison/grafana ;;
    models)   echo "$shared" ;;
    faults|late|longchat) echo "$shared" test/e2e/faultllm.py test/e2e/flaky.sh ;;
    team|roles|change|marketing|routines|commander|operator|leaving|crew|chats)
              echo "$shared" test/e2e/apps ;;
    *)        echo "$shared" ;;
  esac
}

say()   { printf '\n==> [%s] %s\n' "$(date +%H:%M:%S)" "$*"; }
# The VMs: vm_* of test/vm/vm.sh.
# shellcheck source=test/vm/vm.sh
. "$ROOT/test/vm/vm.sh"
in_vm() { vm_exec "$VM" -- "$@"; }
exists() { vm_exists "$VM"; }

# ---------- the steps ----------

# A fresh Ubuntu VM with Docker, ZFS and the other base packages, the repo,
# and one virtual NVMe drive (test/vm/nvme.sh) for Garrison's pool.
step_base() {
  exists && vm_delete "$VM"
  vm_launch "$VM"
  in_vm sudo bash -c 'export DEBIAN_FRONTEND=noninteractive
    apt-get update -qq
    apt-get install -y -qq docker.io zfsutils-linux git curl openssl dnsmasq-base python3-yaml >/dev/null
    systemctl enable --now docker >/dev/null'
  sync_repo
  in_vm sudo garrison/test/vm/nvme.sh 20G
}

# The installer, then its setup in the browser as a person does it (the
# first root admin, the AI providers, the default model), then the test
# people.
step_install() {
  sync_repo
  put_llm_key
  put_provider_keys
  in_vm sudo garrison/install.sh --answers "garrison/$ANSWERS" --name "$BASE_VM"
  in_vm sudo bash -c "cd garrison && UI='${UI:-}' SETUP_PROVIDERS='$PROVIDERS' SETUP_DEFAULT='$DEFAULT_MODEL' WAIT_READY=600 test/e2e/smoke.sh setup"
  in_vm sudo bash -c 'cd garrison && test/e2e/add-test-users.sh'
  smoke system
}

# Signing in through Keycloak as admin, alice and bob, and what each may do.
step_login() {
  sync_repo
  smoke login
}

# The deployer deploying from the Git server, monitoring data, app stacks.
step_platform() {
  sync_repo
  smoke platform
}

# The agents' models, chosen on the Models page as a root admin does
# (AGENT_MODELS): what the scenarios with agents start from.
step_models() {
  sync_repo
  put_llm_key
  in_vm sudo bash -c "cd garrison && UI='${UI:-}' AGENT_MODELS='$AGENT_MODELS' WAIT_READY=600 test/e2e/smoke.sh models"
}

# The unit agents talking to the real LLM, with alice's and bob's rights.
step_agents() { scenario agents; }
step_onboarding() { scenario onboarding; }

# A unit with an app of its own, which its agents write as alice asks
# (test/apps/todo.md), built by its pipeline on the user runner and
# deployed by the deployer: todo/app, left running.
step_deploy() {
  sync_repo
  put_llm_key
  smoke deploy
}

# The machine loses its power: a hard reset, with no shutdown, and then
# no settle (as after a snapshot's boot); everything must come back by
# itself (scenario reboot).
step_reboot() {
  sync_repo
  local before now= i
  before=$(in_vm cat /proc/sys/kernel/random/boot_id)
  # The reset ends the session at once, and Incus boots the VM again, as a
  # machine whose power came back; one found stopped is started. It writes
  # what is cached first: the repo sync_repo just unpacked was lost to it.
  timeout 20 test/vm/vm.sh exec "$VM" -- sudo sh -c 'sync; echo b > /proc/sysrq-trigger' >/dev/null 2>&1 || true
  for i in $(seq 1 60); do
    [ "$(vm_state "$VM")" != stopped ] || vm_start "$VM" >/dev/null 2>&1 || true
    now=$(timeout 20 test/vm/vm.sh exec "$VM" -- cat /proc/sys/kernel/random/boot_id 2>/dev/null) &&
      [ -n "$now" ] && [ "$now" != "$before" ] && break
    sleep 5
  done
  [ -n "$now" ] && [ "$now" != "$before" ] || { echo "the VM did not come back from its reset" >&2; return 1; }
  smoke reboot
}

# The fixture team and the scenarios that grow from it (docs/scenarios.md):
# people ask the agents of todo for changes, rights, screenshots, routines.
# Talk to the real LLM.
scenario() {
  sync_repo
  put_llm_key
  smoke "$1"
}
step_team()      { scenario team; }
step_roles()     { scenario roles; }
step_invites()   { browser_scenario invites; }
# Two people on one list of todo's app, live, in two browsers.
step_live()      { browser_scenario live; }

# The install image (installer/iso), as on a machine from a USB stick: $VM
# is made from it, not cloned (fresh_iso). Ubuntu's installer installs by
# itself on the VM's disk, the VM starts from it, and the first boot runs
# Garrison's installer with test/answers/iso.env; then scenario iso.
fresh_iso() {
  local iso=$ROOT/bin/garrison-iso.iso i
  say "Building the install image"
  installer/iso/build.sh --answers test/answers/iso.env --disk largest --test \
    --login "ubuntu:$(openssl passwd -6 "$(openssl rand -hex 12)")" --out "${iso#"$ROOT/"}" || return 1
  say "Booting it in $VM, an empty VM"
  vm_launch_iso "$VM" "$iso" 60 || return 1
  # Ubuntu's installer, then the boot from the disk: up to 40 minutes.
  # Incus's agent answers in the installer already, so the sign is
  # Garrison's copy at /opt/garrison, which only the installed system has
  # there (the installer writes it under /target).
  for i in $(seq 240); do
    ic exec "$VM" -- test -x /opt/garrison/install.sh >/dev/null 2>&1 && { say "Ubuntu is installed, in $((i * 10 / 60)) minutes"; return 0; }
    sleep 10
  done
  say "Ubuntu's installer did not finish within 40 minutes"
  return 1
}
step_iso() {
  local i
  # The first boot's installer: up to 40 minutes.
  for i in $(seq 240); do
    # /etc/garrison is root's alone.
    in_vm sudo test -e /etc/garrison/installed && break
    in_vm systemctl is-failed --quiet garrison-firstboot && break
    sleep 10
  done
  in_vm sudo tail -n 40 /var/log/garrison-install.log || true
  in_vm sudo test -e /etc/garrison/installed || { echo "Garrison's first boot did not install it" >&2; return 1; }
  sync_repo
  smoke iso
}
step_stories()   { browser_scenario stories; }
step_autonomy()  { browser_scenario autonomy; }
step_change()    { scenario change; }
step_marketing() { scenario marketing; }
step_routines()  { scenario routines; }
step_commander() { scenario commander; }
step_crew()      { scenario crew; }
step_chats()     { scenario chats; }
step_faults()    { scenario faults; }
step_soak()      { scenario soak; }
step_crowd()     { scenario crowd; }
step_late()      { scenario late; }
step_rights()    { scenario rights; }
step_longchat()  { scenario longchat; }
step_incident()  { scenario incident; }
step_rotation()  { scenario rotation; }
step_smallbiz()  { scenario smallbiz; }
step_club()      { scenario club; }
step_jobs()      { scenario jobs; }
step_webapp()    { scenario webapp; }
step_rollback()  { scenario rollback; }
step_cve()       { scenario cve; }
step_operator()  { scenario operator; }
step_leaving()   { scenario leaving; }

# Scenario 10 of docs/scenarios.md: alice has the agents make a unit, a
# repo from a template and its stack, deploys it, changes it on dev through
# an agent and merges dev into main. Talks to the real LLM.
step_journey() {
  sync_repo
  put_llm_key
  smoke journey
}

# An app moves to another unit with its repo, data, routine and secret:
# no LLM.
step_transfer() {
  sync_repo
  smoke transfer
}

# An agent's throwaway VM: the operator starts one, works in it, stops it.
step_vmwork() {
  sync_repo
  smoke vmwork
}

# A VM as a service of a stack: KubeVirt runs it, its disks on ZFS. No LLM.
step_vms() {
  sync_repo
  smoke vms
}

step_releases() {
  sync_repo
  smoke releases
}

step_pools() {
  sync_repo
  smoke pools
}

step_rename() {
  sync_repo
  smoke rename
}

step_letsencrypt() {
  sync_repo
  smoke letsencrypt
}

step_signup() {
  sync_repo
  smoke signup
}

# A repo's dependency updates, by the chain dependency-updates (LLM).
step_updates() {
  sync_repo
  put_llm_key
  smoke updates
}

# An update of Grafana by the agents, merged and deployed by itself (LLM).
step_sysupdate() {
  sync_repo
  put_llm_key
  smoke sysupdate
}

step_research() {
  sync_repo
  put_llm_key
  smoke research
}

# The browser scenarios (test/ui/NAME.py): people click and type in the app,
# its chats with the agents and its changes too. ui: from the unit todo to its
# todo app deployed, a screenshot and a routine's question;
# people: joining and leaving todo; guided: vague requests, and the agents
# asking what is meant; threads: going on in a chat. Talk to the real LLM. The screenshots
# of every step land in bin/ui-shots/NAME/.
browser_scenario() {
  sync_repo
  put_llm_key
  local rc=0 shots=$ROOT/bin/ui-shots/$1
  smoke "$1" || rc=$?
  in_vm sudo tar -C /var/tmp -cf /home/ubuntu/ui-shots.tar garrison-ui 2>/dev/null &&
    in_vm sudo chmod 644 /home/ubuntu/ui-shots.tar &&
    vm_pull "$VM" ui-shots.tar "$ROOT/bin/ui-shots-$1.tar" &&
    rm -rf "$shots" && mkdir -p "$shots" &&
    tar -C "$shots" --strip-components=1 -xf "$ROOT/bin/ui-shots-$1.tar" || true
  rm -f "$ROOT/bin/ui-shots-$1.tar"
  return $rc
}
# A second machine, $VM-node2, a clone of base, joins deploy's with
# `install.sh --join` and a larger drive, so new data goes there; scenario
# nodes then checks what runs where, and an app's data there. The machine is
# deleted when the scenario passes and kept, stopped, when it fails.
step_nodes() {
  sync_repo
  local main=$VM node=$VM-node2 join rc=0
  vm_exists "$node" && vm_delete "$node"
  say "Cloning ${NUMBER[base]} base into $node"
  clone_from base "$node"
  # Apps only: less than the main machine needs.
  vm_memory "$node" 3G
  vm_start "$node" >/dev/null
  trap 'vm_stop "$node" >/dev/null 2>&1 || true' EXIT
  VM=$node sync_repo
  # Its drive (from base) grown, so its pool has the most free space.
  VM=$node in_vm sudo garrison/test/vm/nvme.sh 40G
  join=$(in_vm sudo bash -c 'cd garrison && ./install.sh --join-command')
  VM=$node in_vm sudo bash -c "cd garrison && ${join#sudo } --pool-device /dev/loop40 --name node2" || rc=$?
  [ $rc != 0 ] || VM=$main smoke nodes || rc=$?
  trap - EXIT
  if [ $rc = 0 ] && [ "${KEEP:-}" != 1 ]; then
    vm_delete "$node"
  else
    vm_stop "$node" >/dev/null 2>&1 || true
  fi
  return $rc
}

step_ui()     { browser_scenario ui; }
step_people() { browser_scenario people; }
step_guided() { browser_scenario guided; }
step_threads() { browser_scenario threads; }

# voice: bob talks with the commander, his question a recording played into
# the browser's microphone, on the real speech services of this computer
# (TTS_URL, STT_URL; skipped without them). As browser_scenario, with the
# services' addresses passed on.
step_voice() {
  sync_repo
  put_llm_key
  local rc=0 shots=$ROOT/bin/ui-shots/voice
  in_vm sudo bash -c "cd garrison && UI='${UI:-}' TTS_URL='$TTS_URL' STT_URL='$STT_URL' WAIT_READY=600 test/e2e/smoke.sh voice" || rc=$?
  in_vm sudo tar -C /var/tmp -cf /home/ubuntu/ui-shots.tar garrison-ui 2>/dev/null &&
    in_vm sudo chmod 644 /home/ubuntu/ui-shots.tar &&
    vm_pull "$VM" ui-shots.tar "$ROOT/bin/ui-shots-voice.tar" &&
    rm -rf "$shots" && mkdir -p "$shots" &&
    tar -C "$shots" --strip-components=1 -xf "$ROOT/bin/ui-shots-voice.tar" || true
  rm -f "$ROOT/bin/ui-shots-voice.tar"
  return $rc
}

# A unit's media library and its file browser; @designer makes pictures
# and a video with a fake ComfyUI outside Garrison, then cuts a short.
# Talks to the real LLM.
step_media() {
  sync_repo
  put_llm_key
  in_vm sudo bash -c "cd garrison && UI='${UI:-}' COMFYUI_URL='$COMFYUI_URL' WAIT_READY=600 test/e2e/smoke.sh media"
}

# animalfacts: a YouTube channel as a unit; @designer sets up its project
# with no workflow given and makes five narrated 30-second shorts, on the
# real ComfyUI and text-to-speech service of this computer (skipped without
# them). The shorts land in bin/animalfacts/ to watch. Talks to the real LLM.
step_animalfacts() {
  sync_repo
  put_llm_key
  local rc=0 out=$ROOT/bin/animalfacts
  in_vm sudo bash -c "cd garrison && UI='${UI:-}' COMFYUI_URL='$COMFYUI_URL' TTS_URL='$TTS_URL' WAIT_READY=600 test/e2e/smoke.sh animalfacts" || rc=$?
  if in_vm test -s /home/ubuntu/animalfacts.tar; then
    vm_pull "$VM" animalfacts.tar "$ROOT/bin/animalfacts.tar" &&
      rm -rf "$out" && mkdir -p "$out" && tar -C "$out" -xf "$ROOT/bin/animalfacts.tar" || true
    rm -f "$ROOT/bin/animalfacts.tar"
  fi
  return $rc
}

# Every kind of thing a unit holds, made, read, changed and removed:
# the unit itself, its people, repos, agents with grants, apps with
# their data, secrets and hostnames. No LLM.
step_crud() {
  sync_repo
  smoke crud
}

# ---------- helpers ----------

# Puts a placeholder in /etc/garrison/llm-api-key in the VM: the providers'
# keys go in through the setup (put_provider_keys), and the scenarios that
# talk to the agents look for this file.
put_llm_key() {
  in_vm sudo bash -c 'mkdir -p -m 700 /etc/garrison && [ -s /etc/garrison/llm-api-key ] || { (umask 077; printf providers > /etc/garrison/llm-api-key); }'
}

# Puts the key of each provider of PROVIDERS that has one in
# /etc/garrison/test-provider-keys/<name> in the VM, as files, never on a
# command line, for the scenario setup to give on its page.
put_provider_keys() {
  local p name key file=$ROOT/bin/provider-key-$VM
  for p in $PROVIDERS; do
    name=${p%%=*}
    key=$(provider_key "$name")
    [ -n "$key" ] || continue
    (umask 077; printf '%s' "$key" > "$file")
    vm_push "$file" "$VM" provider-key
    rm -f "$file"
    in_vm sudo bash -c "mkdir -p -m 700 /etc/garrison/test-provider-keys && install -m 600 ~ubuntu/provider-key /etc/garrison/test-provider-keys/$name && rm ~ubuntu/provider-key"
  done
}

smoke() {
  in_vm sudo bash -c "cd garrison && UI='${UI:-}' WAIT_READY=600 test/e2e/smoke.sh $*"
}

# Puts this checkout into the VM at ~/garrison: tracked and new files, never
# ignored ones such as .env, plus the garrison binary for the host.
sync_repo() {
  # Built once before parallel branches start (BUILT=1), never by two at once.
  [ -n "${BUILT:-}" ] || make --no-print-directory build >/dev/null
  local archive=$ROOT/bin/garrison-$VM.tar   # one per VM
  { git ls-files -co --exclude-standard | while read -r f; do [ -e "$f" ] && echo "$f"; done; echo bin/garrison; } \
    | tar -c -f "$archive" -T -
  in_vm rm -rf garrison garrison.tar
  vm_push "$archive" "$VM" garrison.tar
  rm -f "$archive"
  in_vm mkdir garrison
  in_vm tar -x -f garrison.tar -C garrison
  in_vm rm garrison.tar
}

# path STEP: the steps from base to STEP.
path() {
  local s=$1 out=()
  while [ -n "$s" ]; do out=("$s" "${out[@]}"); s=${PARENT[$s]}; done
  echo "${out[@]}"
}

# descendants STEP: STEP and every step that grows from it.
descendants() {
  local s
  echo "$1"
  for s in "${STEPS[@]}"; do
    [ "${PARENT[$s]}" = "$1" ] && descendants "$s"
  done
}

# fingerprint STEP: of the step's definition and inputs, chained with its
# parent's. Piped straight into sha256sum: no temporary file, so parallel
# branches cannot collide.
fingerprint() {
  local s prev= files
  for s in $(path "$1"); do
    prev=$({
      echo "$prev"
      declare -f "step_$s" sync_repo smoke put_llm_key put_provider_keys
      [[ $(declare -f "step_$s") == *scenario* ]] && declare -f scenario browser_scenario
      [ "$s" = install ] && echo "PROVIDERS=$PROVIDERS DEFAULT_MODEL=$DEFAULT_MODEL AGENT_MODELS=$AGENT_MODELS"
      [ "$s" = media ] && echo "COMFYUI_URL=$COMFYUI_URL"
      [ "$s" = animalfacts ] && echo "COMFYUI_URL=$COMFYUI_URL TTS_URL=$TTS_URL"
      [ "$s" = voice ] && echo "TTS_URL=$TTS_URL STT_URL=$STT_URL"
      [ "$s" = models ] && echo "AGENT_MODELS=$AGENT_MODELS"
      files=$(inputs "$s")
      # Without paths, git ls-files would list the whole repo.
      if [ -n "$files" ]; then
        # shellcheck disable=SC2086
        git ls-files -co --exclude-standard -- $files | sort | while read -r f; do
          [ -f "$f" ] && { echo "$f"; cat "$f"; }
        done
      fi
    } | sha256sum | cut -c1-16)
  done
  echo "$prev"
}

# The fingerprint stored with a step's snapshot, or nothing.
snapshot_of() { vm_stamp "$VM" "$1"; }

# stamp STEP: what a step's snapshot or green mark records: the
# fingerprint of its files, and the stamp of the parent's snapshot it was
# made from. A fixture built on an older snapshot of its parent is thus
# stale once the parent is made again, and a run takes it when the step
# starts, so files changed while it runs are never credited to it.
stamp() {
  local p=${PARENT[$1]:-} from=
  [ -z "$p" ] || from=$(VM=$(vm_of "$p") snapshot_of "$p")
  printf '%s\n%s\n' "$(fingerprint "$1")" "$from" | sha256sum | cut -c1-16
}

valid() { local have; have=$(snapshot_of "$1"); [ -n "$have" ] && [ "$have" = "$(stamp "$1")" ]; }

# Snapshots are taken of a stopped VM, its disks consistent.
# save STEP [STAMP]: the snapshot of STEP, recording STAMP (taken when the
# step started; stamp now without one).
save() {
  local step=$1 fp=${2:-}
  [ -n "$fp" ] || fp=$(stamp "$step")
  local t0=$SECONDS
  say "Saving snapshot ${NUMBER[$step]} $step"
  # A guest that does not power off within five minutes (it happened, with
  # many containers) is forced off once its disks are synced: without a stop
  # there is no snapshot, and later steps have nothing to start from. A
  # failed try boots the VM fully, and the next stops it again; without a
  # snapshot after three, the fixture is not green and the step fails.
  local try i done=
  for try in 1 2 3; do
    if [ "$try" -gt 1 ]; then
      say "No snapshot yet; booting $VM to stop it again (try $try of 3)"
      vm_start "$VM" || true
    fi
    in_vm sudo sync || true
    if ! vm_stop "$VM"; then
      say "The VM did not stop; forcing it off"
      vm_stop "$VM" --force
    fi
    for i in $(seq 12); do
      stopped "$VM" && break
      sleep 5
      vm_stop "$VM" --force >/dev/null 2>&1
    done
    stopped "$VM" || continue
    [ -n "$(snapshot_of "$step")" ] && vm_unsnapshot "$VM" "$step"
    if vm_snapshot "$VM" "$step" "$fp" >/dev/null; then
      done=1
      break
    fi
  done
  vm_start "$VM"
  if [ -z "$done" ]; then
    say "Incus took no snapshot ${NUMBER[$step]} $step"
    return 1
  fi
  say "Snapshot ${NUMBER[$step]} $step took $((SECONDS - t0))s (stop, snapshot, boot)"
}


# readdress: a clone has a new IP address (and hostname). k3s takes the new
# address when it starts, keeping its node name (install.sh); this waits
# until the API answers and the node is Ready again.
readdress() {
  in_vm sudo bash -c '
    for i in $(seq 90); do
      kubectl get --raw /readyz >/dev/null 2>&1 && kubectl wait --for=condition=Ready node --all --timeout=5s >/dev/null 2>&1 && exit 0
      sleep 2
    done
    echo "k3s is not ready on the clone" >&2; kubectl get nodes >&2; exit 1'
}

# settle: after the clone boots, every workload of the platform rolls out
# again; this waits until each is available.
settle() {
  in_vm sudo bash -c '
    # Every pod running and ready since this boot (test/e2e/ready.sh).
    if ! garrison/test/e2e/ready.sh 600; then
      kubectl --namespace garrison get pods >&2
      exit 1
    fi
    # BuildKit runs outside the cluster, in Docker, on the builds network;
    # after a clone boots its name can be gone from that network, and
    # pipelines fail with "lookup garrison-buildkit ... server misbehaving".
    # It is restarted until a client on the builds network reaches it by name.
    systemctl is-enabled --quiet garrison-buildkit.service 2>/dev/null || exit 0
    for i in $(seq 1 6); do
      systemctl restart garrison-buildkit.service
      for j in $(seq 1 10); do
        sleep 3
        docker run --rm --network garrison-builds --entrypoint buildctl moby/buildkit:v0.35.2 \
          --addr tcp://garrison-buildkit:1234 debug workers >/dev/null 2>&1 && exit 0
      done
      echo "BuildKit is not reachable on the builds network; restarting it" >&2
    done
    echo "BuildKit still unreachable on the builds network" >&2
    exit 1'
}



# ---------- the tree ----------

is_fixture() { [[ $FIXTURES == *" $1 "* ]]; }
in_trunk()   { [[ $TRUNK == *" $1 "* ]]; }
# vm_of STEP: the VM a fixture's snapshot, or a scenario's run, lives in.
vm_of() { if in_trunk "$1"; then echo "$BASE_VM"; else echo "$BASE_VM-$1"; fi; }
children() { local s; for s in "${STEPS[@]}"; do [ "${PARENT[$s]}" = "$1" ] && echo "$s"; done; return 0; }
green_of() { cat "$ROOT/bin/green/$1" 2>/dev/null || true; }
needed() { [[ $NEEDED == *" $1 "* ]]; }
minutes() { printf '%dm%02ds' $(($1 / 60)) $(($1 % 60)); }

# status STEP STATE: records how a step went, for the summary.
status() {
  echo "$2" > "$ROOT/bin/state/$1"
  say "${NUMBER[$1]} $1: $2"
}

# skip_below STEP: what grows from a failed fixture does not run.
skip_below() {
  local c
  for c in $(children "$1"); do
    needed "$c" || continue
    status "$c" "skipped (${NUMBER[$1]} $1 failed)"
    skip_below "$c"
  done
}

# A pool of JOBS slots: a job holds one while its VM runs. Fixtures go
# first, as scenarios wait for them: a scenario takes a slot only while no
# fixture waits for one (acquire fixture).
acquire() {
  local i
  [ "${1:-}" = fixture ] && touch "$ROOT/bin/slots/want-$BASHPID"
  while :; do
    if [ "${1:-}" = fixture ] || ! compgen -G "$ROOT/bin/slots/want-*" >/dev/null; then
      for i in $(seq "$JOBS"); do
        # bash's noclobber creates the file with O_EXCL: one job wins. Not
        # mkdir: Ubuntu 26.04's (uutils) tells several racing jobs that each
        # made the same directory, and four ran at once with JOBS=2.
        if (set -C; echo "$BASHPID" > "$ROOT/bin/slots/$i") 2>/dev/null; then
          SLOT=$i
          rm -f "$ROOT/bin/slots/want-$BASHPID"
          slot_log "+$SLOT"
          return 0
        fi
      done
    fi
    sleep 3
  done
}
release() { slot_log "-$SLOT"; rm -f "$ROOT/bin/slots/$SLOT"; }
# slot_log CHANGE: a slot taken (+N) or given back (-N), by which job and
# process, to bin/slots.log: what to read when more VMs run than JOBS.
slot_log() { echo "$(date +%T) ${VM#"$BASE_VM"} $BASHPID $1 [$(cd "$ROOT/bin/slots" && echo [0-9]*)]" >> "$ROOT/bin/slots.log"; }

# stopped NAME: whether the VM is stopped.
stopped() { [ "$(vm_state "$1")" = stopped ]; }
# clone_from STEP DEST: DEST becomes a copy of the fixture STEP's VM at its
# snapshot (vm_clone).
clone_from() { vm_clone "$(vm_of "$1")" "$1" "$2"; }

# free_gb: the memory the host has available, in whole GB.
free_gb() { awk '/^MemAvailable:/ { print int($2 / 1048576) }' /proc/meminfo; }

# running_vms: how many VMs of ours run (or boot) now, but the one someone
# plays on (its memory counts in free_gb all the same).
running_vms() {
  local mine=; [ -z "$(playing)" ] || mine=$(vm_of "$(playing)")
  vm_list | awk -F, -v p="$BASE_VM" -v mine="$mine" \
    '($1 == p || index($1, p "-") == 1) && $1 != mine && $2 !~ /^(stopped|deleted|suspended)$/' | wc -l
}

# growing_gb: how much more memory the VMs of ours that run may still take,
# each up to its limit.
growing_gb() {
  local v sum=0
  for v in $(vm_list | awk -F, -v p="$BASE_VM" \
      '($1 == p || index($1, p "-") == 1) && $2 == "running" { print $1 }'); do
    sum=$((sum + $(vm_memory_left "$v")))
  done
  echo $sum
}

# heavy STEP: whether STEP is one of HEAVY.
heavy() { [[ $HEAVY == *" $1 "* ]]; }
# heavy_running: the VMs of ours of HEAVY scenarios that run now.
heavy_running() {
  local v
  for v in $(vm_list | awk -F, -v p="$BASE_VM" 'index($1, p "-") == 1 && $2 !~ /^(stopped|deleted|suspended)$/ { print $1 }'); do
    heavy "${v#"$BASE_VM-"}" && echo "$v"
  done
}

# start_vm NAME: boots the VM once fewer than JOBS of ours run and the host
# has FREE_GB available besides what those may still take, one boot at a
# time; a HEAVY scenario's only when none of ours runs, and none while one
# does. A VM just booted holds little of its memory: counting free memory
# alone let a seventh boot while six ran, and with four at once the host
# came down to 3G free as they grew.
start_vm() {
  (
    flock 9
    local said= free grow
    while :; do
      free=$(free_gb) grow=$(growing_gb)
      if [ "$(running_vms)" -ge 1 ] && { heavy "${1#"$BASE_VM-"}" || [ -n "$(heavy_running)" ]; }; then
        [ -n "$said" ] || { say "Waiting to boot $1: a heavy scenario runs alone (HEAVY)"; said=1; }
        sleep 10; continue
      fi
      [ "$(running_vms)" -ge "$JOBS" ] || [ $((free - grow)) -lt "$FREE_GB" ] || break
      [ -n "$said" ] || { say "Waiting to boot $1: $(running_vms) VM(s) of ours run (at most $JOBS), ${FREE_GB}G of free memory needed (now ${free}G, of which the running VMs may still take ${grow}G)"; said=1; }
      sleep 10
    done
    vm_start "$1" >/dev/null
  ) 9>"$ROOT/bin/lock-memory"
}

# stop_leftovers: a run that ended without cleaning up (the computer
# crashed, or the run was killed) leaves its VMs running and holding memory.
# No run drives them now (the lock in main), so each is stopped: a fixture's
# is restored from its snapshot before it is used, a scenario's replaced
# when it runs again, and a failed one stays to look at.
stop_leftovers() {
  local v
  for v in $(vm_list | awk -F, -v p="$BASE_VM" \
      '($1 == p || index($1, p "-") == 1) && $2 !~ /^(stopped|deleted|suspended)$/ { print $1 }'); do
    [ -n "$(playing)" ] && [ "$v" = "$(vm_of "$(playing)")" ] && continue   # someone plays on it
    say "Stopping $v, left running by an earlier run"
    vm_stop "$v" >/dev/null 2>&1 || vm_stop "$v" --force >/dev/null 2>&1 || true
  done
}

# fit_jobs: at most as many jobs as the available memory holds VMs of 8G
# (FREE_GB each, the first one's margin kept for the host).
fit_jobs() {
  local fit=$(( $(free_gb) / FREE_GB ))
  [ "$fit" -ge 1 ] || fit=1
  if [ "$fit" -lt "$JOBS" ]; then
    say "$(free_gb)G of memory available: $fit VM(s) at once instead of $JOBS"
    JOBS=$fit
  fi
}

# fresh STEP: $VM becomes a new clone of STEP's parent, booted, with its
# swarm formed on the clone's address and every service running again.
fresh() {
  exists && vm_delete "$VM"
  # A step with a VM of its own making (fresh_iso).
  if declare -F "fresh_$1" >/dev/null; then "fresh_$1"; return; fi
  say "Cloning ${NUMBER[${PARENT[$1]}]} ${PARENT[$1]} into $VM"
  clone_from "${PARENT[$1]}" "$VM" || return 1
  # A scenario's VM is smaller than a fixture's: the most a guest used was
  # under 4G, and its cache takes the rest. A fixture keeps its size, which
  # its snapshot holds.
  is_fixture "$1" || vm_memory "$VM" "${SCENARIO_MEM[$1]:-$SCENARIO_GB}G" || return 1
  start_vm "$VM" || return 1
  readdress || return 1
  local t0=$SECONDS
  settle || return 1
  say "Restarted the clone's services in $((SECONDS - t0))s"
}

# run_step STEP: the step in $VM, timed. Not called after || or &&: bash
# would then ignore set -e in the step, and a failing command would not stop it.
run_step() {
  local t0=$SECONDS rc
  say "Step ${NUMBER[$1]} $1"
  ( set -e; "step_$1" )
  rc=$?
  echo $((SECONDS - t0)) > "$ROOT/bin/times/$1"
  say "Step ${NUMBER[$1]} $1 took $(minutes $((SECONDS - t0)))"
  return $rc
}

# trunk LAST: base, install and login, in $VM, from the newest valid snapshot,
# up to LAST.
trunk() {
  local last=$1 s resume= steps=() rc fp
  read -r -a steps <<<"$(path "$last")"
  if exists; then
    for s in "${steps[@]}"; do
      valid "$s" || break
      resume=$s
    done
  fi
  if [ "$resume" = "$last" ]; then
    status "$last" "green already"
    return 0
  fi
  if [ -n "$resume" ]; then
    say "Restoring snapshot ${NUMBER[$resume]} $resume"
    vm_stop "$VM" 2>/dev/null || true
    if vm_restore "$VM" "$resume" >/dev/null; then
      start_vm "$VM" || return 1
    else
      say "Could not restore $VM to its snapshot $resume: it is made anew"
      resume=
    fi
  fi
  local go=${resume:+no}
  for s in "${steps[@]}"; do
    if [ "$go" = no ]; then
      [ "$s" = "$resume" ] && go=yes
      continue
    fi
    fp=$(stamp "$s")
    run_step "$s"
    rc=$?
    if [ $rc != 0 ]; then
      status "$s" failed
      return $rc
    fi
    save "$s" "$fp"
    rc=$?
    if [ $rc != 0 ]; then
      status "$s" failed
      return $rc
    fi
    status "$s" green
  done
}

# grow FIXTURE: its fixtures and scenarios that are needed, each in a job of
# its own; waits for them all.
grow() {
  local c pids=() rc=0 p
  for c in $(children "$1"); do
    needed "$c" || continue
    if is_fixture "$c"; then fixture_job "$c" & else scenario_job "$c" & fi
    pids+=($!)
  done
  for p in "${pids[@]}"; do wait "$p" || rc=1; done
  return $rc
}

# fixture_job STEP: a fixture below the trunk, kept from its snapshot when
# valid, else made in a new clone of its parent and saved; then what grows
# from it. Logs to bin/steps-STEP.log.
fixture_job() {
  set +e
  local s=$1 log=$ROOT/bin/steps-$1.log rc=0 fp
  VM=$(vm_of "$s")
  if exists && valid "$s"; then
    status "$s" "green already"
  else
    acquire fixture
    status "$s" "running (log: ${log#"$ROOT/"})"
    {
      fp=$(stamp "$s")
      fresh "$s"; rc=$?
      if [ $rc = 0 ]; then run_step "$s"; rc=$?; fi
      if [ $rc = 0 ]; then save "$s" "$fp"; rc=$?; fi
      vm_stop "$VM" >/dev/null 2>&1 || vm_stop "$VM" --force >/dev/null 2>&1
    } > "$log" 2>&1
    release
    if [ $rc != 0 ]; then
      status "$s" failed
      report "$log"
      skip_below "$s"
      return 1
    fi
    status "$s" "green, $(minutes "$(cat "$ROOT/bin/times/$s")")"
  fi
  grow "$s"
}

# scenario_job STEP: a scenario, unless green already, in a new clone of its
# fixture; the clone is deleted when it passes (KEEP=1 keeps it, stopped)
# and kept, stopped, when it fails. Logs to bin/steps-STEP.log.
scenario_job() {
  set +e
  local s=$1 log=$ROOT/bin/steps-$1.log fp rc=0
  VM=$(vm_of "$s")
  fp=$(stamp "$s")
  if [ "$(green_of "$s")" = "$fp" ]; then
    status "$s" "green already"
    return 0
  fi
  rm -f "$ROOT/bin/green/$s"
  acquire
  status "$s" "running (log: ${log#"$ROOT/"})"
  {
    fresh "$s"; rc=$?
    if [ $rc = 0 ]; then run_step "$s"; rc=$?; agent_traces "$s"; fi
    [ $rc = 0 ] || service_logs "$s"
    vm_stop "$VM" >/dev/null 2>&1 || vm_stop "$VM" --force >/dev/null 2>&1
  } > "$log" 2>&1
  release
  if [ $rc != 0 ]; then
    status "$s" "failed (its VM $VM is kept)"
    report "$log"
    return 1
  fi
  echo "$fp" > "$ROOT/bin/green/$s"
  [ "${KEEP:-}" = 1 ] || vm_delete "$VM"
  status "$s" "green, $(minutes "$(cat "$ROOT/bin/times/$s")")"
}

# service_logs STEP: the logs of every workload of the platform in the job's
# VM, to bin/logs/STEP/<workload>.log, kept from before the VM stops: a pod
# starts afresh when the VM boots again, without its old logs.
service_logs() {
  local dir=$ROOT/bin/logs/$1 w
  rm -rf "$dir" && mkdir -p "$dir"
  for w in $(in_vm sudo kubectl --namespace garrison get deployments,daemonsets --output name 2>/dev/null); do
    in_vm sudo timeout 60 kubectl --namespace garrison logs "$w" --all-containers --timestamps --tail 5000 > "$dir/${w#*/}.log" 2>&1
  done
  echo "==> the services' logs are in ${dir#"$ROOT/"}/"
}

# agent_traces STEP: the agents' turns in the job's VM (agent_traces: what
# each was told, every tool call with its arguments and real answer), to
# bin/traces/STEP.jsonl, one JSON object per line, passed or failed:
# garrison eval -record makes an eval of one (test/README.md).
agent_traces() {
  mkdir -p "$ROOT/bin/traces"
  in_vm sudo timeout 120 kubectl --namespace garrison exec deploy/postgres -c postgres -- \
    psql -U garrison -d garrison -At -c 'SELECT row_to_json(t) FROM agent_traces t ORDER BY id' \
    > "$ROOT/bin/traces/$1.jsonl" 2>/dev/null || rm -f "$ROOT/bin/traces/$1.jsonl"
}

# report LOG: the failures in a job's log.
report() { grep -E '^(FAIL|==> .*(failed|did not))' -A2 "$1" | head -40 || true; }

# forget STEP: STEP and what grows from it are no longer green.
forget() {
  local s
  for s in $(descendants "$1"); do
    if is_fixture "$s"; then
      if VM=$(vm_of "$s") exists && [ -n "$(VM=$(vm_of "$s") snapshot_of "$s")" ]; then
        vm_stop "$(vm_of "$s")" 2>/dev/null || true
        vm_unsnapshot "$(vm_of "$s")" "$s"
      fi
    else
      rm -f "$ROOT/bin/green/$s"
    fi
  done
}

list() {
  local s have want state indent kind took
  printf '%-26s %-9s %-7s %-8s %s\n' STEP KIND STATE TOOK VM
  for s in "${STEPS[@]}"; do
    if is_fixture "$s"; then
      kind=fixture; have=$(VM=$(vm_of "$s") snapshot_of "$s")
    else
      kind=scenario; have=$(green_of "$s")
    fi
    want=$(stamp "$s")
    if [ -z "$have" ]; then state=none; elif [ "$have" = "$want" ]; then state=green; else state=stale; fi
    took=-; [ -f "$ROOT/bin/times/$s" ] && took=$(minutes "$(cat "$ROOT/bin/times/$s")")
    indent=$(printf '%*s' $(( ($(path "$s" | wc -w) - 1) * 2 )) '')
    printf '%-26s %-9s %-7s %-8s %s\n' "$indent${NUMBER[$s]} $s" "$kind" "$state" "$took" "$(vm_of "$s")"
  done
}

# ---------- playing: one fixture, yours in the browser ----------

# playing: the fixture someone plays on now (bin/play), if any.
playing() { cat "$ROOT/bin/play" 2>/dev/null || true; }

# play FIXTURE: resets the fixture's VM to its snapshot, boots it, points
# this computer's DNS at it and opens the browser; runs leave it alone
# until `--play off`.
play() {
  VM=$(vm_of "$1")
  say "Resetting $VM to ${NUMBER[$1]} $1, for you to play with"
  vm_stop "$VM" >/dev/null 2>&1 || vm_stop "$VM" --force >/dev/null 2>&1 || true
  vm_restore "$VM" "$1" >/dev/null || { say "Could not restore $VM to its snapshot $1"; return 1; }
  start_vm "$VM" || return 1
  readdress && settle || { say "$VM did not come up"; return 1; }
  echo "$1" > "$ROOT/bin/play"
  VM=$VM test/vm/dns.sh
  # shellcheck disable=SC1090
  local url=https://$(. "$ANSWERS" && echo "$DOMAIN")
  say "$VM is yours: $url ('test/vm/steps.sh --play off' to give it back)"
  if command -v xdg-open >/dev/null && [ -n "${DISPLAY:-}${WAYLAND_DISPLAY:-}" ]; then
    xdg-open "$url" >/dev/null 2>&1 8>&- &
  fi
}

# ---------- main ----------

mkdir -p "$ROOT/bin/green" "$ROOT/bin/state" "$ROOT/bin/times"
targets=() from= full= play_on=
while [ $# -gt 0 ]; do
  case $1 in
    --list)   list; exit 0 ;;
    --clean)  for v in $(vm_list | awk -F, -v p="$VM" '$1 == p || index($1, p "-") == 1 { print $1 }'); do
                vm_delete "$v"; echo "deleted $v"
              done
              rm -rf "$ROOT/bin/green" "$ROOT/bin/state" "$ROOT/bin/times" "$ROOT/bin/play"; exit 0 ;;
    --from)   from=${2:?--from needs a step}; shift 2 ;;
    --play)   play_on=models; shift
              case ${1:-} in models|deploy|team) play_on=$1; shift ;; off) play_on=off; shift ;; esac ;;
    --full)   full=1; shift ;;
    --dev)    full=dev; shift ;;
    --boot)   full=boot; shift ;;
    --quick)  full=; shift ;;
    --ui)     UI=1; shift ;;
    -*)       echo "unknown option: $1" >&2; exit 2 ;;
    *)        targets+=("$1"); shift ;;
  esac
done
if [ "$play_on" = off ]; then
  if [ -n "$(playing)" ]; then
    VM=$(vm_of "$(playing)"); vm_stop "$VM" >/dev/null 2>&1 || true
    echo "stopped $VM; runs may use it again"
  fi
  rm -f "$ROOT/bin/play"; exit 0
fi
if [ -n "$play_on" ]; then
  # A new fixture to play with replaces the old one.
  rm -f "$ROOT/bin/play"
  targets+=("$play_on")
fi
if [ ${#targets[@]} = 0 ]; then
  for s in "${STEPS[@]}"; do
    case $full in
      1)   is_fixture "$s" || targets+=("$s") ;;
      dev) [[ $DEV == *" $s "* ]] && targets+=("$s") ;;
      boot) [[ $BOOT == *" $s "* ]] && targets+=("$s") ;;
      *)   [[ $QUICK == *" $s "* ]] && targets+=("$s") ;;
    esac
  done
fi
for s in "${targets[@]}" $from; do
  [ -n "${NUMBER[$s]:-}" ] || { echo "unknown step: $s (steps: ${STEPS[*]})" >&2; exit 2; }
done
NEEDED=" "
for t in "${targets[@]}"; do
  for s in $(path "$t"); do needed "$s" || NEEDED+="$s "; done
done
# One run at a time: it may then stop whatever VM of ours is still running.
# Opened without emptying it: a run refused here keeps the running one's ID.
# Someone plays on a fixture: what would reset its VM waits until they stop.
if [ -n "$(playing)" ] && needed "$(playing)"; then
  echo "$(vm_of "$(playing)") is in use for playing (fixture $(playing)), and this run would reset it." >&2
  echo "Stop playing first: test/vm/steps.sh --play off" >&2
  exit 1
fi
exec 8>>"$ROOT/bin/lock-run"
flock -n 8 || { echo "another test/vm/steps.sh is running (bin/lock-run)" >&2; exit 1; }
echo $$ > "$ROOT/bin/lock-run"   # its process ID, for test/vm/watch.py
# The run's output also goes to bin/steps.out, for test/vm/watch.py.
exec > >(tee "$ROOT/bin/steps.out" 8>&-) 2>&1
stop_leftovers
fit_jobs
# A full pool stops a running VM where it is, without a word.
pool=$(vm_pool_free)
if [ "$pool" -lt "${POOL_GB:-40}" ]; then
  echo "only ${pool}G are free in the VMs' storage pool (POOL_GB=${POOL_GB:-40} are needed): 'test/vm/steps.sh --clean' deletes the tests' VMs" >&2
  exit 1
fi
[ -z "$from" ] || forget "$from"
rm -rf "$ROOT/bin/slots" "$ROOT/bin/slots.log" && mkdir -p "$ROOT/bin/slots"
rm -f "$ROOT/bin/state/"*

# The agents' evals, with the dev and the full tier, before any VM: what
# they decide, on the real LLM, in sandboxes on this machine's Docker.
evals_rc=0
if [ "$full" = 1 ] || [ "$full" = dev ]; then
  say "Evals: running (log: bin/steps-evals.log)"
  set +e
  ENV_FILE="$ROOT/.env" "$ROOT/test/evals.sh" -runs 10 -out "$ROOT/bin/evals" > "$ROOT/bin/steps-evals.log" 2>&1
  evals_rc=$?
  set -e
  grep -aE ' (ok|FAIL)( \(.*\))?$|^      [0-9]+× |cases passed' "$ROOT/bin/steps-evals.log" || true
  if [ $evals_rc = 0 ]; then say "Evals: green"; else say "Evals: failed"; fi
fi

# The trunk, as far as it is needed.
last=
for s in base install login; do needed "$s" && last=$s; done
set +e
trunk "$last"
rc=$?
set -e
[ $rc = 0 ] || { echo; list; say "Failed: ${NUMBER[$last]} $last, or a step before it"; exit 1; }
vm_stop "$VM" 2>/dev/null || true

# The rest, in parallel, built once for all of them.
make --no-print-directory build >/dev/null
export BUILT=1
set +e
grow login
set -e

echo
list
# How often the agents needed Garrison's own words: each scenario asks as
# people do first, and says "retry ..." when it had to ask again in
# Garrison's words (docs/scenarios.md, "Ask as people do").
retried=()
for s in "${targets[@]}"; do
  n=$(grep -c '^retry ' "$ROOT/bin/steps-$s.log" 2>/dev/null) || n=0
  [ "${n:-0}" -gt 0 ] && retried+=("$s $n")
done
[ ${#retried[@]} -eq 0 ] || say "Asked again in Garrison's words: ${retried[*]} (grep '^retry ' bin/steps-<step>.log)"
# soak's numbers, one line per run, for the trend: bin/soak.tsv.
if [[ " ${targets[*]} " == *" soak "* ]] && grep -q '^soak' "$ROOT/bin/steps-soak.log" 2>/dev/null; then
  grep '^soak' "$ROOT/bin/steps-soak.log" | tail -n1 | sed "s/^soak/soak\t$(git -C "$ROOT" rev-parse --short=12 HEAD)/" >> "$ROOT/bin/soak.tsv"
  say "Soak, the last runs (bin/soak.tsv):"
  tail -n 5 "$ROOT/bin/soak.tsv" | cut -f2- | column -t -s $'\t'
fi
# After the full tier: which of the evals' tool answers the gateway no
# longer gives, by the turns the scenarios recorded (bin/traces). It only
# reports; a case that differs is its author's to look at.
if [ "$full" = 1 ] && compgen -G "$ROOT/bin/traces/*.jsonl" >/dev/null; then
  ENV_FILE="$ROOT/.env" "$ROOT/test/evals.sh" -answers "$ROOT/bin/traces" > "$ROOT/bin/steps-answers.log" 2>&1 || true
  say "Evals' tool answers: $(tail -1 "$ROOT/bin/steps-answers.log") (log: bin/steps-answers.log)"
fi
failed=()
for s in "${STEPS[@]}"; do
  case $(cat "$ROOT/bin/state/$s" 2>/dev/null) in failed*|skipped*) failed+=("${NUMBER[$s]} $s") ;; esac
done
[ $evals_rc = 0 ] || failed+=("evals")
# What the agents' turns lost time on (test/vm/waste.py), of a full run.
if [ "$full" = 1 ] && compgen -G "$ROOT/bin/traces/*.jsonl" >/dev/null; then
  python3 "$ROOT/test/vm/waste.py" "$ROOT"/bin/traces/*.jsonl > "$ROOT/bin/steps-waste.log" 2>&1 || true
  say "What the agents lost time on: bin/steps-waste.log"
fi
if [ ${#failed[@]} -gt 0 ]; then
  say "Failed: ${failed[*]} (logs: bin/steps-<step>.log)"
  exit 1
fi
say "Green: ${targets[*]}"
# A green full run of main publishes what it showed: the walkthrough's
# pictures and the installer's output, and the website (test/vm/publish.sh).
if [ "$full" = 1 ] && [ "${PUBLISH:-1}" != 0 ]; then
  "$ROOT/test/vm/publish.sh" || say "Publish: failed (test/vm/publish.sh)"
fi
[ -z "$play_on" ] || { play "$play_on"; exit $?; }
# The browser goes to the fixture with the apps, todo's, unless someone
# plays on another one.
if [ "${OPEN:-1}" != 0 ] && [ -z "$(playing)" ] && needed deploy && VM=$(vm_of deploy) exists; then
  vm_start "$(vm_of deploy)" >/dev/null 2>&1 || true
  VM=$(vm_of deploy) test/vm/dns.sh
  # shellcheck disable=SC1090
  url=https://keycloak.$(. "$ANSWERS" && echo "$DOMAIN")
  if command -v xdg-open >/dev/null && [ -n "${DISPLAY:-}${WAYLAND_DISPLAY:-}" ]; then
    xdg-open "$url" >/dev/null 2>&1 8>&- &   # without the run lock
    echo "Opened $url"
  else
    echo "Open $url"
  fi
fi
