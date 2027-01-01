#!/usr/bin/env bash
# The end-to-end test as a tree of steps on Incus VMs (test/vm/vm.sh; set
# up once with test/vm/setup-incus.sh). A fixture is a
# state that scenarios start from (Garrison installed, a unit with its
# app deployed): green, it is saved as a VM snapshot. A scenario is a test
# that starts from its fixture: it runs in a clone of the fixture's VM, which
# is thrown away when it passes and kept, stopped, when it fails. So a change
# reruns only the fixtures and scenarios it affects, and a failure in one does
# not stop the others. The VMs run Talos, one at a time.
#
# The scenarios of one fixture run one after another in one clone, their lane:
# Garrison is started there once and snapshotted with its memory, and each
# scenario begins by jumping back to that moment (vm_jump), which takes half a
# minute where a clone's boot takes five. Each still has a machine nothing
# else has touched.
#
#   test/vm/steps.sh               the modules (test/vm/modules.sh) that what
#                                  changed since dev touches; on dev itself,
#                                  since main
#   test/vm/steps.sh --since REF   those touched since REF
#   test/vm/steps.sh --module people,agents  these modules
#   test/vm/steps.sh --all         the evals and every module (for main)
#   test/vm/steps.sh --plan ...    only says what would run, and for how long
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
#   FREE_GB=12 test/vm/steps.sh    a VM boots only while the host has this
#                                  much memory available (default 10)
#   SCENARIO_GB=10 test/vm/steps.sh a scenario's VM's memory (default 8, as
#                                  a fixture's; 6 is too little for the agents)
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
# from it) use the providers of PROVIDERS. So does the fixture deploy.
#
# A fixture's snapshot, or a scenario's green mark (bin/green/<step>), is
# valid while the files its step depends on, and those of every step on its
# way from base, are unchanged: each records a fingerprint of them. Starting
# from a snapshot boots the VM, so every step also tests a restart.
#
# After a green run, this computer's DNS points at the VM with the apps
# (test/vm/dns.sh) and Keycloak opens in the browser. OPEN=0 skips that.
set -euo pipefail

VM=${VM:-garrison-test}
BASE_VM=$VM   # VM changes to the VM of each job; names come from this
ROOT=$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)
ANSWERS=${ANSWERS:-test/answers/selfsigned.env}
JOBS=1   # they share the machine's address (vm.sh)
FREE_GB=${FREE_GB:-10}   # memory a VM waits for before it boots: its 8G and a margin
SCENARIO_GB=${SCENARIO_GB:-8}   # a scenario's VM: its guest used under 4G
# until KubeVirt and CDI came, which take 0.9 GiB more doing nothing; in 6G
# the agents' scenarios then ran out of memory (Postgres, Keycloak killed;
# the Kubernetes API too slow for KubeVirt's own leader elections).
# HEAVY scenarios run alone, one after another: no other VM of ours runs
# beside one (start_vm). Theirs are the agents' sandboxes and browsers, the
# designer's videos, an agent's VM; two at once ran short on the host.
HEAVY=" agents films shop outside wishes ui live updates sysupdate stories change chats leaving threads people commander guided media research autonomy animalfacts vmwork faults soak crowd late rights longchat incident rotation smallbiz club "
# Scenarios that need more than SCENARIO_GB, by name in GB; each has a
# VM of its own (OWN), as a lane keeps its size. vmwork's agent starts a VM
# of 2 GiB beside the platform's pods, whose requests, with those of Talos's
# own Kubernetes (0.9 GiB, which k3s did not reserve), are 5.3 of 7 GiB at 8.
# films' Jellyfin asks for 2 GiB, which did not fit there either.
declare -A SCENARIO_MEM=([vmwork]=10 [films]=10)
cd "$ROOT"

# The tree. Fixtures [F] are saved as snapshots; the others are scenarios.
#
#   1 base [F] - 2 install [F] - 3 login [F] -+- 4.1 platform
#                                             +- 4.2 crud
#                                             +- 4.3 ui
#                                             +- 4.6 releases
#                                             +- 4.8 webapp
#                                             +- 4.9 rollback
#                                             +- 4.4 models [F] -+- 5.1 media
#                                                                +- 5.7 animalfacts
#                                                                +- 5.8 agents
#                                                                +- 5.21 sysupdate
#                                                                +- 5.25 films
#                                                                +- 5.32 shop
#                                                                +- 4.5 deploy [F] -+- 5.2 journey
#                                                                                   +- 5.3 people
#                                                                                   +- 5.6 research
#                                                                                   +- 5.9 transfer
#                                                                                   +- 5.14 pools
#                                                                                   +- 5.17 signup
#                                                                                   +- 5.18 live
#                                                                                   +- 5.19 updates
#                                                                                   +- 5.20 cve
#                                                                                   +- 5.22 letsencrypt
#                                                                                   +- 5.23 rename
#                                                                                   +- 5.24 nodes
#                                                                                   +- 5.26 wishes
#                                                                                   +- 5.27 share
#                                                                                   +- 5.28 domains
#                                                                                   +- 5.29 play
#                                                                                   +- 5.30 photos
#                                                                                   +- 5.31 notify
#                                                                                   +- 5.33 outside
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
STEPS=(base install login platform crud ui releases webapp rollback models media animalfacts agents onboarding films shop vmwork sysupdate deploy cve letsencrypt domains pools rename nodes signup share play photos notify outside live wishes updates journey people research transfer vms team roles change marketing routines commander operator leaving guided threads invites stories autonomy crew chats voice faults soak crowd late rights longchat incident rotation smallbiz club jobs reboot)
declare -A PARENT=([base]="" [install]=base [login]=install [platform]=login [crud]=login [ui]=login [releases]=login [webapp]=login [rollback]=login
  [models]=login [media]=models [animalfacts]=models [agents]=models [onboarding]=models [films]=models [shop]=models [vmwork]=models [sysupdate]=models [deploy]=models [journey]=deploy [people]=deploy [research]=deploy [transfer]=deploy [vms]=deploy [pools]=deploy [signup]=deploy [share]=deploy [play]=deploy [photos]=deploy [notify]=deploy [outside]=deploy [live]=deploy [wishes]=deploy [updates]=deploy [cve]=deploy [letsencrypt]=deploy [domains]=deploy [rename]=deploy [nodes]=deploy [team]=deploy [reboot]=deploy
  [roles]=team [change]=team [marketing]=team [routines]=team [commander]=team [operator]=team [leaving]=team [guided]=team [threads]=team [invites]=team [stories]=team [autonomy]=team [crew]=team [chats]=team [voice]=team [faults]=team [soak]=team [crowd]=team [late]=team [rights]=team [longchat]=team [incident]=team [rotation]=team [smallbiz]=team [club]=team [jobs]=team)
declare -A NUMBER=([base]=1 [install]=2 [login]=3 [platform]=4.1 [crud]=4.2 [ui]=4.3 [releases]=4.6 [webapp]=4.8 [rollback]=4.9
  [models]=4.4 [media]=5.1 [animalfacts]=5.7 [agents]=5.8 [onboarding]=5.11 [films]=5.25 [shop]=5.32 [vmwork]=5.13 [deploy]=4.5 [journey]=5.2 [people]=5.3 [research]=5.6 [transfer]=5.9 [vms]=5.12 [pools]=5.14 [signup]=5.17 [share]=5.27 [play]=5.29 [photos]=5.30 [notify]=5.31 [outside]=5.33 [live]=5.18 [wishes]=5.26 [updates]=5.19 [cve]=5.20 [letsencrypt]=5.22 [domains]=5.28 [rename]=5.23 [nodes]=5.24 [sysupdate]=5.21 [team]=5.4 [reboot]=5.10
  [roles]=6.1 [change]=6.2 [marketing]=6.3 [routines]=6.4 [commander]=6.5 [operator]=6.6 [leaving]=6.7 [guided]=6.8 [threads]=6.9 [invites]=6.10 [stories]=6.11 [autonomy]=6.12 [crew]=6.13 [chats]=6.14 [voice]=6.15 [faults]=6.16 [soak]=6.17 [crowd]=6.18 [late]=6.19 [rights]=6.20 [longchat]=6.21 [incident]=6.22 [rotation]=6.23 [smallbiz]=6.24 [club]=6.25 [jobs]=6.26)
FIXTURES=" base install login models deploy team "
# Scenarios with a VM of their own instead of their fixture's lane: reboot
# resets the machine, vmwork and films need a larger one (SCENARIO_MEM), pools plugs a
# disk in, which Incus allows only on a VM not to be saved with its memory.
OWN=" reboot vmwork pools films "
# Which part of Garrison each tests, and which parts a change touches.
# shellcheck source=test/vm/modules.sh
. "$ROOT/test/vm/modules.sh"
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
# The model that looks at the pictures people send in a chat (the scenario
# photos), provider/model; empty: photos is skipped.
SEES_MODEL=$(server_setting SEES_MODEL)
[[ $SEES_MODEL =~ ^([a-z0-9-]+/[A-Za-z0-9/:._-]+)?$ ]] || { echo "SEES_MODEL: provider/model, not '$SEES_MODEL'" >&2; exit 2; }
[ -z "$SEES_MODEL" ] || [[ " $PROVIDERS" == *" ${SEES_MODEL%%/*}="* ]] || { echo "SEES_MODEL: $SEES_MODEL names no provider of PROVIDERS" >&2; exit 2; }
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
    base)     echo install.sh installer garrison control-plane schemas templates files sandbox ui go.mod go.sum "$ANSWERS" test/vm/vm.sh test/vm/box.yaml test/ui/Dockerfile test/ui/install.py ;;
    install)  echo test/e2e/add-test-users.sh test/e2e/scenarios/setup.sh test/e2e/lib.sh ;;
    login)    echo "$shared" test/e2e/scenarios/system.sh ;;
    platform) echo "$shared" test/e2e/stacks ;;
    webapp)   echo "$shared" templates/app installer/push-repo.sh ;;
    deploy)   echo "$shared" templates/app test/apps/todo.md test/e2e/apps/quotes installer/push-repo.sh ;;
    play)     echo "$shared" test/e2e/apps test/ui/Dockerfile test/ui/run.sh test/ui/pod.py test/ui/lib.py test/ui/play.py ;;
    live)     echo "$shared" test/apps test/ui/Dockerfile test/ui/run.sh test/ui/pod.py test/ui/lib.py test/ui/live.py test/ui/live_ready.py ;;
    ui)       echo "$shared" test/apps test/ui/Dockerfile test/ui/run.sh test/ui/pod.py test/ui/lib.py "test/ui/$1.py" ;;
    people|share|photos|guided|threads|invites|stories|autonomy|voice)
              echo "$shared" test/ui/Dockerfile test/ui/run.sh test/ui/pod.py test/ui/lib.py "test/ui/$1.py" ;;
    media|animalfacts)
              echo "$shared" test/e2e/media templates/unit-config/README.md ;;
    research) echo "$shared" templates/app/topic templates/garrison-config/chains ;;
    notify)   echo "$shared" test/e2e/pushservice.py test/ui/Dockerfile test/ui/run.sh test/ui/pod.py test/ui/lib.py test/ui/notify.py ;;
    domains)  echo "$shared" test/e2e/scenarios/letsencrypt.sh test/ui/Dockerfile test/ui/run.sh test/ui/pod.py test/ui/lib.py test/ui/domains.py ;;
    updates)  echo "$shared" templates/app/web templates/garrison-config/chains ;;
    sysupdate) echo "$shared" templates/garrison-config/chains garrison/grafana ;;
    models)   echo "$shared" ;;
    nodes)    echo "$shared" test/ui/join.py ;;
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

# A new machine, installed as a person does it: from Garrison's install image,
# built from this checkout, on its page in a browser (vm_launch). Then the box
# the tests run in.
step_base() {
  exists && vm_delete "$VM"
  vm_launch "$VM"
  sync_repo
  boot_done
}

# boot_done: Talos says that the VM's boot is done. One of its services that
# never comes up shows nowhere else, and Talos restarts the machine after 70
# minutes of it, longer than most scenarios last.
boot_done() {
  local i f log
  for i in $(seq 30); do
    # The log before it too, as it may just have begun a new one.
    log=$(for f in machined.log.1 machined.log; do vt read /var/log/$f </dev/null 2>/dev/null; done | grep -a "boot sequence: " | tail -n 1) || true
    [[ $log != *"boot sequence: done"* ]] || { echo "ok    Talos's boot is done"; return 0; }
    sleep 5
  done
  echo "FAIL  Talos's boot is not done: it restarts the machine after 70 minutes. Its last word: ${log:-none}"
  vt services </dev/null || true
  return 1
}

# Garrison's own setup, as a person does it (the first root admin, the AI
# providers, the default model), then the test people.
step_install() {
  sync_repo
  put_llm_key
  put_provider_keys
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
step_films() { scenario films; }
# A hobby that becomes a small business: its website, a photo, a first post.
step_shop()  { scenario shop; }
step_wishes() { scenario wishes; }

# A unit with an app of its own, which its agents write as alice asks
# (test/apps/todo.md), built by its pipeline on the user runner and
# deployed by the deployer: todo/web, left running.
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
    # /ready: Kubernetes shows the box as ready from before the reset for a
    # while, though it is only installing its commands (test/vm/box.yaml).
    now=$(timeout 20 test/vm/vm.sh exec "$VM" -- sh -c '[ -e /ready ] && cat /proc/sys/kernel/random/boot_id' 2>/dev/null) &&
      [ -n "$now" ] && [ "$now" != "$before" ] && break
    sleep 5
  done
  [ -n "$now" ] && [ "$now" != "$before" ] || { echo "the VM did not come back from its reset" >&2; return 1; }
  smoke reboot
  boot_done
}

# The machine is called tidworth from then on, and restarts as such: the box is
# another pod afterwards, on the new node.
step_rename() {
  sync_repo
  in_vm sudo bash -c "cd garrison && WAIT_READY=600 PART=before test/e2e/smoke.sh rename"
  local i back=
  for i in $(seq 1 180); do
    timeout 20 "$VM_KEYS/bin/kubectl" --kubeconfig "$VM_KEYS/kubeconfig" --request-timeout=10s wait --for=condition=Ready node/tidworth --timeout=5s >/dev/null 2>&1 && { back=1; break; }
    sleep 5
  done
  [ -n "$back" ] || { echo "no machine tidworth is ready after 15 minutes" >&2; vk get nodes,pods --all-namespaces --output wide >&2 || true; return 1; }
  vm_agent "$VM"
  in_vm sudo bash -c "cd garrison && WAIT_READY=900 PART=after test/e2e/smoke.sh rename"
}

# A second machine beside the first, joined from the install image's page: its
# disk is larger, so its pool has the most free space.
step_nodes() {
  local free; free=$(free_gb)
  [ "$free" -ge 8 ] || { echo "a second VM needs 8 GB of free memory: $free GB are" >&2; return 1; }
  sync_repo
  local node=$BASE_VM-node2 rc=0
  ! vm_exists "$node" || vm_delete "$node"
  trap 'vm_stop_second "$node"' EXIT
  vm_join "$node" aldershot && smoke nodes || rc=$?
  trap - EXIT
  if [ $rc = 0 ] && [ "${KEEP:-}" != 1 ]; then vm_delete "$node"; else vm_stop_second "$node"; fi
  return $rc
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
# An app sent to friends by a link, opened by two of them (no agents).
step_share()     { browser_scenario share; }
# A game an agent plays with two players at once, and films.
step_play()      { browser_scenario play; }
# A receipt sent in the chat, and the model that looks at it.
step_photos()    { browser_scenario photos photos_smoke; }
photos_smoke()   { in_vm sudo bash -c "cd garrison && SEES_MODEL='$SEES_MODEL' WAIT_READY=600 test/e2e/smoke.sh photos"; }
# What is new, told on alice's phone while Garrison is closed.
step_notify()    { browser_scenario notify; }
# What is pushed from outside Garrison: proposed, read, and merged or held.
step_outside()   { scenario outside; }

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

# The disk is plugged in while the VM runs, as a person would a USB drive.
step_pools() {
  sync_repo
  vm_plug "$VM" 3GiB || { echo "the disk could not be plugged in" >&2; return 1; }
  smoke pools
  vm_unplug "$VM"   # a volume of its own, it would stay when the VM goes
}

# Certificates from an ACME server: Pebble, a test's, on the machine; then the
# installer once more, from this computer, with the keys the page gave, as a
# person changes the answers of a machine that runs.
step_letsencrypt() { acme_scenario letsencrypt; }
# The units' own domains: the same, as their certificates come from there too,
# then in the browser.
step_domains() { browser_scenario domains acme_scenario; }
# acme_scenario NAME: the parts before and after the installer runs again.
acme_scenario() {
  sync_repo
  local work=$ROOT/bin/$1 c
  rm -rf "$work"; mkdir -p "$work"; chmod 700 "$work"
  # The certificate of Pebble's own API, which its image has no shell to give.
  c=$(docker create ghcr.io/letsencrypt/pebble:2.10.3)
  docker cp "$c:/test/certs/pebble.minica.pem" "$work/" >/dev/null
  docker rm "$c" >/dev/null
  vm_push "$work/pebble.minica.pem" "$VM" pebble.minica.pem
  in_vm sudo bash -c "cd garrison && WAIT_READY=600 PART=before test/e2e/smoke.sh $1" || return 1
  cp -r "$VM_KEYS" "$work/keys"
  in_vm sudo cat /etc/garrison/acme-test/roots.pem > "$work/keys/roots.pem" </dev/null
  in_vm sudo cat /etc/garrison/acme-test/dns.env > "$work/keys/acme-dns.env" </dev/null
  in_vm sudo cat /etc/garrison/acme-test/answers.env >> "$work/keys/answers.env" </dev/null
  echo "# the installer, again, with Let's Encrypt (Pebble)"
  installer/talos/install.sh --answers "$work/keys/answers.env" --node "$VM_IP" --work "$work/keys" </dev/null || return 1
  in_vm sudo bash -c "cd garrison && WAIT_READY=600 PART=after test/e2e/smoke.sh $1" || return 1
  rm -rf "$work"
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
# browser_scenario NAME [COMMAND]: a scenario with a part in the browser, whose
# screenshots come here; COMMAND NAME plays it, by default smoke.
browser_scenario() {
  sync_repo
  put_llm_key
  local rc=0 shots=$ROOT/bin/ui-shots/$1
  "${2:-smoke}" "$1" || rc=$?
  in_vm sudo tar -C /var/tmp -cf /home/ubuntu/ui-shots.tar garrison-ui 2>/dev/null &&
    in_vm sudo chmod 644 /home/ubuntu/ui-shots.tar &&
    vm_pull "$VM" ui-shots.tar "$ROOT/bin/ui-shots-$1.tar" &&
    rm -rf "$shots" && mkdir -p "$shots" &&
    tar -C "$shots" --strip-components=1 -xf "$ROOT/bin/ui-shots-$1.tar" || true
  rm -f "$ROOT/bin/ui-shots-$1.tar"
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
  in_vm install -m 755 garrison/bin/garrison /usr/local/bin/garrison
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
      [ "$s" = photos ] && echo "SEES_MODEL=$SEES_MODEL"
      [ "$s" = voice ] && echo "TTS_URL=$TTS_URL STT_URL=$STT_URL"
      [ "$s" = models ] && echo "AGENT_MODELS=$AGENT_MODELS"
      files=$(inputs "$s")
      # Without paths, git ls-files would list the whole repo.
      if [ -n "$files" ]; then
        # Garrison's own unit tests are no part of what is installed.
        # shellcheck disable=SC2086
        git ls-files -co --exclude-standard -- $files | grep -vE '_test\.go$|/testdata/|^ui/test/' | sort | while read -r f; do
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
# save STEP [STAMP [off]]: the snapshot of STEP, recording STAMP (taken when
# the step started; stamp now without one); the VM is booted again, or with
# off stays stopped.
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
    [ "$step" != base ] || vm_eject "$VM"
    [ -n "$(snapshot_of "$step")" ] && vm_unsnapshot "$VM" "$step"
    if vm_snapshot "$VM" "$step" "$fp" >/dev/null; then
      done=1
      break
    fi
  done
  [ "${3:-}" = off ] || vm_start "$VM"
  if [ -z "$done" ]; then
    say "Incus took no snapshot ${NUMBER[$step]} $step"
    return 1
  fi
  say "Snapshot ${NUMBER[$step]} $step took $((SECONDS - t0))s (stop, snapshot, boot)"
}


# readdress: waits until the clone's API answers and its node is Ready again.
readdress() {
  in_vm sudo bash -c '
    for i in $(seq 90); do
      kubectl get --raw /readyz >/dev/null 2>&1 && kubectl wait --for=condition=Ready node --all --timeout=5s >/dev/null 2>&1 && exit 0
      sleep 2
    done
    echo "Kubernetes is not ready on the clone" >&2; kubectl get nodes >&2; exit 1'
}

# settle: after the clone boots, every workload of the platform rolls out
# again; this waits until each is available.
settle() {
  in_vm sudo bash -c '
    # Every pod running and ready since this boot (test/e2e/ready.sh).
    if ! garrison/test/e2e/ready.sh 600; then
      kubectl --namespace garrison get pods >&2
      exit 1
    fi'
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
# step_in VM: the step that runs in VM: a lane's is written down (start_vm),
# any other VM is named after its own.
step_in() { cat "$ROOT/bin/slots/in-$1" 2>/dev/null || echo "${1#"$BASE_VM-"}"; }
# heavy_running: the VMs of ours of HEAVY scenarios that run now.
heavy_running() {
  local v
  for v in $(vm_list | awk -F, -v p="$BASE_VM" 'index($1, p "-") == 1 && $2 !~ /^(stopped|deleted|suspended)$/ { print $1 }'); do
    heavy "$(step_in "$v")" && echo "$v"
  done
}

# start_vm NAME [STEP [jump]]: boots the VM for STEP (NAME's own without one),
# or with jump takes the lane back to its start, once fewer than JOBS of ours run and the host
# has FREE_GB available besides what those may still take, one boot at a
# time; a HEAVY scenario's only when none of ours runs, and none while one
# does. A VM just booted holds little of its memory: counting free memory
# alone let a seventh boot while six ran, and with four at once the host
# came down to 3G free as they grew.
start_vm() {
  (
    flock 9
    local said= free grow step=${2:-${1#"$BASE_VM-"}} need
    # A larger VM (SCENARIO_MEM) waits for as much more.
    need=$((FREE_GB + ${SCENARIO_MEM[$step]:-$SCENARIO_GB} - SCENARIO_GB))
    while :; do
      free=$(free_gb) grow=$(growing_gb)
      if [ "$(running_vms)" -ge 1 ] && { heavy "$step" || [ -n "$(heavy_running)" ]; }; then
        [ -n "$said" ] || { say "Waiting to boot $1: a heavy scenario runs alone (HEAVY)"; said=1; }
        sleep 10; continue
      fi
      [ "$(running_vms)" -ge "$JOBS" ] || [ $((free - grow)) -lt "$need" ] || break
      [ -n "$said" ] || { say "Waiting to boot $1: $(running_vms) VM(s) of ours run (at most $JOBS), ${need}G of free memory needed (now ${free}G, of which the running VMs may still take ${grow}G)"; said=1; }
      sleep 10
    done
    [ -z "${2:-}" ] || echo "$2" > "$ROOT/bin/slots/in-$1"
    if [ "${3:-}" = jump ]; then vm_jump "$1" ready; else vm_start "$1" >/dev/null; fi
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
  # A lane is one run's.
  for v in $(vm_list | cut -d, -f1 | grep "^$BASE_VM-lane-"); do vm_delete "$v"; done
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

# fresh STEP: $VM becomes a new clone of STEP's parent, booted, with
# every service running again.
fresh() {
  exists && vm_delete "$VM"
  # A step with a VM of its own making.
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

# lane_of STEP: the lane of the scenarios of STEP's fixture.
lane_of() { echo "$BASE_VM-lane-${PARENT[$1]}"; }
# in_lane STEP: STEP runs in its fixture's lane, not in a VM of its own.
in_lane() { [[ $OWN != *" $1 "* ]]; }

# fresh_in_lane STEP: $VM, the lane, is as its fixture left it, with Garrison
# running: made and started the first time, which takes five minutes, then
# only taken back to that moment.
fresh_in_lane() {
  local t0=$SECONDS
  if [ -n "$(vm_state "$VM")" ]; then
    start_vm "$VM" "$1" jump || return 1
  else
    say "Making the lane $VM from ${NUMBER[${PARENT[$1]}]} ${PARENT[$1]}"
    clone_from "${PARENT[$1]}" "$VM" && vm_memory "$VM" "${SCENARIO_GB}G" && vm_freezable "$VM" || return 1
    start_vm "$VM" "$1" || return 1
    readdress && settle && vm_freeze "$VM" ready || return 1
  fi
  # The clock went on by the time since; what watches it (Kubernetes's leases)
  # looks again within seconds.
  in_vm sudo bash -c '
    for i in $(seq 60); do
      kubectl get nodes --no-headers | grep -qw Ready && ! kubectl get nodes --no-headers | grep -qw NotReady &&
        kubectl --namespace garrison get deployments --no-headers | awk "{ split(\$2, n, \"/\"); if (n[1] != n[2]) exit 1 }" && exit 0
      sleep 1
    done
    echo "Garrison is not ready in the lane" >&2; kubectl --namespace garrison get pods >&2; exit 1' || return 1
  fresh_tokens || return 1
  say "The lane is ready in $((SECONDS - t0))s"
}

# fresh_tokens: waits until no pod in $VM holds an expired token for the
# Kubernetes API. A token lives an hour, so a lane taken back to a moment
# longer ago has only expired ones, and the agents' first sandbox failed on
# "the server has asked for the client to provide credentials". The kubelet
# makes new ones when it next looks at a pod, within a minute and a half; a
# changed annotation makes it look now.
fresh_tokens() {
  in_vm sudo bash -c '
    old() { python3 - <<"PY"
import base64, glob, json, time
for f in glob.glob("/proc/1/root/var/lib/kubelet/pods/*/volumes/kubernetes.io~projected/**/token", recursive=True):
    try:
        body = open(f).read().split(".")[1]
        if json.loads(base64.urlsafe_b64decode(body + "=" * (-len(body) % 4)))["exp"] < time.time() + 60:
            print(f.split("/")[8])
    except (OSError, IndexError, ValueError, KeyError):
        pass  # the pod is going, or it is a token of another kind
PY
    }
    [ -n "$(old)" ] || exit 0
    kubectl annotate pods --all --all-namespaces --overwrite "garrison.io/looked-at=$(date +%s)" >/dev/null
    for i in $(seq 150); do [ -n "$(old)" ] || exit 0; sleep 1; done
    echo "pods in the lane still hold expired tokens: $(old | sort -u | tr "\n" " ")" >&2; exit 1'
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

# grow FIXTURE: its fixtures and scenarios that are needed: each fixture and
# each scenario of OWN in a job of its own, the others in one, their lane;
# waits for them all.
grow() {
  local c pids=() rc=0 p lane=()
  for c in $(children "$1"); do
    needed "$c" || continue
    if is_fixture "$c"; then fixture_job "$c" &
    elif in_lane "$c"; then lane+=("$c"); continue
    else scenario_job "$c" & fi
    pids+=($!)
  done
  [ ${#lane[@]} = 0 ] || { lane_job "${lane[@]}" & pids+=($!); }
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
      if [ $rc = 0 ]; then save "$s" "$fp" off; rc=$?; fi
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

# lane_job STEP...: the scenarios of one fixture, one after another in its
# lane, which is gone after the last.
lane_job() {
  local s rc=0
  for s in "$@"; do scenario_job "$s" || rc=1; done
  VM=$(lane_of "$1")
  ! exists || vm_delete "$VM"
  return $rc
}

# scenario_job STEP: a scenario, unless green already, in its fixture's lane
# or, one of OWN, in a new clone of the fixture. When it fails (or with
# KEEP=1), its VM is kept, stopped, as garrison-test-STEP: the lane's too, and
# the next scenario makes the lane anew. Logs to bin/steps-STEP.log.
scenario_job() {
  set +e
  local s=$1 log=$ROOT/bin/steps-$1.log fp rc=0 made
  if in_lane "$s"; then VM=$(lane_of "$s") made=fresh_in_lane; else VM=$(vm_of "$s") made=fresh; fi
  fp=$(stamp "$s")
  if [ "$(green_of "$s")" = "$fp" ]; then
    status "$s" "green already"
    return 0
  fi
  rm -f "$ROOT/bin/green/$s"
  acquire
  status "$s" "running (log: ${log#"$ROOT/"})"
  {
    "$made" "$s"; rc=$?
    if [ $rc = 0 ]; then run_step "$s"; rc=$?; agent_traces "$s"; feed_of "$s"; fi
    # Turned off, not shut down, which takes a machine full of pods a minute
    # and a half: what is kept to look at has its disk written first.
    if [ $rc != 0 ] || [ "${KEEP:-}" = 1 ]; then
      [ $rc = 0 ] || service_logs "$s"
      in_vm sudo timeout 60 sync
      vm_stop "$VM" --force
      if [ "$VM" != "$(vm_of "$s")" ]; then
        [ -z "$(vm_state "$(vm_of "$s")")" ] || vm_delete "$(vm_of "$s")"
        vm_unsnapshot "$VM" ready
        vm_rename "$VM" "$(vm_of "$s")"
      fi
    elif in_lane "$s"; then vm_stop "$VM" --force
    else vm_delete "$VM"; fi
    rm -f "$ROOT/bin/slots/in-$VM"
  } > "$log" 2>&1
  release
  if [ $rc != 0 ]; then
    status "$s" "failed (its VM $(vm_of "$s") is kept)"
    report "$log"
    return 1
  fi
  echo "$fp" > "$ROOT/bin/green/$s"
  status "$s" "green, $(minutes "$(cat "$ROOT/bin/times/$s")")"
}

# out_of_memory: says so if the kernel of the job's VM killed programs for
# want of memory: what failed then is the VM's size, not what the checks say.
out_of_memory() {
  local n
  n=$(in_vm sudo sh -c 'dmesg | grep -c "Out of memory: Killed process"' 2>/dev/null </dev/null)
  [ "${n:-0}" -eq 0 ] || echo "==> THE VM RAN OUT OF MEMORY: its kernel killed $n programs (SCENARIO_GB=$SCENARIO_GB); see dmesg in it"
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
  out_of_memory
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

# feed_of STEP: what else happened in the job's VM, to bin/feed/STEP/, for the
# conversations the website replays (docs/walkthrough/talks.py): the feed's
# events, the agents' messages in the chats, the merged changes of all repos
# as diffs, and the apps' containers and addresses, by name only (a pod's
# description may hold more than others may see).
feed_of() {
  local d="$ROOT/bin/feed/$1"
  rm -rf "$d"; mkdir -p "$d"
  local k=(in_vm sudo timeout 120 kubectl)
  local sql=("${k[@]}" --namespace garrison exec deploy/postgres -c postgres -- psql -U garrison -d garrison -At -c)
  "${sql[@]}" 'SELECT row_to_json(e) FROM events e ORDER BY id' > "$d/events.jsonl" 2>/dev/null || true
  "${sql[@]}" "SELECT row_to_json(m) FROM (SELECT m.at, c.person, c.agent, m.text FROM chat_messages m JOIN chats c ON c.id = m.chat WHERE m.role = 'agent' ORDER BY m.id) m" > "$d/messages.jsonl" 2>/dev/null || true
  "${k[@]}" --namespace garrison exec deploy/git -- sh -c 'for r in /data/git/repos/*.git; do git -c safe.directory="*" -C "$r" log --first-parent --merges -m -p -U1 --no-color --format="commit %H" --branches 2>/dev/null; done' > "$d/changes.diff" 2>/dev/null || true
  "${k[@]}" get pods -A -l garrison.app --field-selector status.phase=Running --no-headers -o 'custom-columns=U:.metadata.labels.garrison\.unit,A:.metadata.labels.garrison\.app,E:.metadata.labels.garrison\.environment,S:.metadata.labels.garrison\.io/service,P:.metadata.name,IP:.status.podIP,I:.spec.containers[0].image' > "$d/pods.txt" 2>/dev/null || true
  "${k[@]}" get ingresses -A -l garrison.app --no-headers -o 'custom-columns=U:.metadata.labels.garrison\.unit,A:.metadata.labels.garrison\.app,E:.metadata.labels.garrison\.environment,S:.spec.rules[0].http.paths[0].backend.service.name,R:.spec.rules[0].http.paths[0].path,H:.spec.rules[*].host,M:.metadata.annotations.traefik\.ingress\.kubernetes\.io/router\.middlewares' > "$d/addresses.txt" 2>/dev/null || true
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
  echo "only by name:$BY_NAME"
}

# plan_of: what a run of NEEDED would do now: what is stale, by module, with
# the minutes it took last, and what is green already.
plan_of() {
  local s m have sum=0 n=0 green=() line took
  for s in "${STEPS[@]}"; do
    needed "$s" && is_fixture "$s" || continue
    have=$(VM=$(vm_of "$s") snapshot_of "$s")
    [ -z "$have" ] || [ "$have" != "$(stamp "$s")" ] || { green+=("$s"); continue; }
    took=$(cat "$ROOT/bin/times/$s" 2>/dev/null || echo 0)
    line+=" $s($(minutes "$took"))"; sum=$((sum + took + 300))
  done
  [ -z "${line:-}" ] || echo "fixtures  $line"
  for m in "${MODULES[@]}"; do
    line=
    for s in ${MODULE[$m]}; do
      needed "$s" || continue
      if [ "$(green_of "$s")" = "$(stamp "$s")" ]; then green+=("$s"); continue; fi
      took=$(cat "$ROOT/bin/times/$s" 2>/dev/null || echo 300)
      line+=" $s($(minutes "$took"))"; n=$((n + 1)) sum=$((sum + took + 45))
    done
    [ -z "$line" ] || printf '%-9s %s\n' "$m" "$line"
  done
  [ ${#green[@]} = 0 ] || echo "green already: ${green[*]}"
  echo "$n scenarios, at most $((sum / 3600))h$((sum % 3600 / 60))m one after another${evals:+, and the evals}"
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
  local url=https://garrison.$(. "$ANSWERS" && echo "$DOMAIN")
  say "$VM is yours: $url ('test/vm/steps.sh --play off' to give it back)"
  if command -v xdg-open >/dev/null && [ -n "${DISPLAY:-}${WAYLAND_DISPLAY:-}" ]; then
    xdg-open "$url" >/dev/null 2>&1 8>&- &
  fi
}

# ---------- main ----------

mkdir -p "$ROOT/bin/green" "$ROOT/bin/state" "$ROOT/bin/times"
targets=() from= full= play_on= since= plan= named=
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
    --all|--full) full=1; shift ;;
    --since)  since=${2:?--since needs a branch or commit}; shift 2 ;;
    --module) named=1
              # shellcheck disable=SC2046
              targets+=($(scenarios_of $(tr ',' ' ' <<<"${2:?--module needs names: ${MODULES[*]}}"))) || exit 2; shift 2 ;;
    --plan)   plan=1; shift ;;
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
if [ -n "$full" ]; then
  # shellcheck disable=SC2207
  targets=($(scenarios_of "${MODULES[@]}"))
elif [ ${#targets[@]} = 0 ] && [ -z "$from" ]; then
  if [ -z "$since" ]; then
    since=origin/dev
    git merge-base --is-ancestor HEAD origin/dev 2>/dev/null && since=origin/main
  fi
  base=$(git merge-base "$since" HEAD) || exit 2
  echo "Touched since $since (${base:0:12}):"
  # shellcheck disable=SC2207
  targets=($(changed_since "$base" | choose))
  [ ${#targets[@]} -gt 0 ] || { echo "  nothing a test on a VM sees"; exit 0; }
fi
# The evals too, with every module or when what the agents decide changed.
evals=$full
if [ -z "$evals" ] && [ -n "$since" ] && changed_since "${base:-$since}" | grep -qE '^(templates/garrison-config/|control-plane/internal/(evals|agents)/)'; then evals=1; fi
for s in "${targets[@]}" $from; do
  [ -n "${NUMBER[$s]:-}" ] || { echo "unknown step: $s (steps: ${STEPS[*]})" >&2; exit 2; }
done
NEEDED=" "
for t in "${targets[@]}"; do
  for s in $(path "$t"); do needed "$s" || NEEDED+="$s "; done
done
if [ -n "$plan" ]; then plan_of; exit 0; fi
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

# The agents' evals, before any VM: what
# they decide, on the real LLM, in sandboxes on this machine's Docker.
evals_rc=0
if [ -n "$evals" ]; then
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
# After a run of everything: which of the evals' tool answers the gateway no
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
# What the agents' turns lost time on (test/vm/waste.py), of a run of everything.
if [ "$full" = 1 ] && compgen -G "$ROOT/bin/traces/*.jsonl" >/dev/null; then
  python3 "$ROOT/test/vm/waste.py" "$ROOT"/bin/traces/*.jsonl > "$ROOT/bin/steps-waste.log" 2>&1 || true
  say "What the agents lost time on: bin/steps-waste.log"
fi
if [ ${#failed[@]} -gt 0 ]; then
  say "Failed: ${failed[*]} (logs: bin/steps-<step>.log)"
  exit 1
fi
say "Green: ${targets[*]}"
# A green run of everything on main publishes what it showed: the walkthrough's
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
  url=https://keycloak.garrison.$(. "$ANSWERS" && echo "$DOMAIN")
  if command -v xdg-open >/dev/null && [ -n "${DISPLAY:-}${WAYLAND_DISPLAY:-}" ]; then
    xdg-open "$url" >/dev/null 2>&1 8>&- &   # without the run lock
    echo "Opened $url"
  else
    echo "Open $url"
  fi
fi
