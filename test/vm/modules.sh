#!/usr/bin/env bash
# test/vm/modules.sh: the scenarios by the part of Garrison they test, and
# which parts a change touches. steps.sh sources it: without a name it runs
# the modules touched since the branch left dev; --all runs every module.
# Tested without a VM by test/vm/modules_test.sh (make check).

# The modules. Every scenario of steps.sh is in exactly one. NOT_YET
# are not in the tree, as Garrison cannot do on Talos what they test
# (docs/talos.md); --list and a run of everything say so.
NOT_YET="nodes (a second machine), rename (renaming one), letsencrypt, iso (an install image)"
MODULES=(system apps people agents app media machines journeys)
declare -A MODULE=(
  # Garrison itself: the platform, the installer, its updates.
  [system]="platform crud releases rollback cve sysupdate"
  # A unit's apps: built, deployed, their jobs, updates and moves.
  [apps]="webapp jobs updates transfer vms"
  # People, units and what each may do.
  [people]="roles invites people leaving rights signup autonomy club rotation"
  # The agents: talking, working, handing over, and what breaks partway.
  [agents]="agents onboarding vmwork change marketing routines commander operator guided threads crew chats faults late longchat crowd soak"
  # The app's pages, in the browser.
  [app]="ui stories"
  # The designer and the voice.
  [media]="media voice animalfacts"
  # The machine and more of them.
  [machines]="pools reboot"
  # From nothing to something people use, over many parts.
  [journeys]="journey research live incident smallbiz"
)
# What every choice of modules by a change comes with: an app of a unit's own,
# written by the agents and deployed.
CORE="deploy crud"
# In no choice but their own name: animalfacts makes five narrated shorts on
# a real GPU, three hours.
BY_NAME=" animalfacts "

# touched_by PATH: the modules, or the scenario as =NAME, a changed file at
# PATH touches, on one line; nothing for a file no VM test sees, and `all`
# for one this table does not know: too much rather than too little.
touched_by() {
  local s
  case $1 in
    docs/*|experiments/*|installer/iso/*|installer/join.sh|installer/node.sh|test/vm/talos*|test/ui/machine.py|test/evals.sh|test/README.md|.github/*|*.md.tmpl) ;;
    test/e2e/scenarios/*.sh|test/ui/*.py)
      s=$(basename "${1%.*}")
      case $s in nodes|rename|letsencrypt|iso) ;; setup|system|login) echo system ;; models) echo agents ;; deploy) echo apps ;; team) echo people ;; lib|pod|see|walkthrough) echo app ;; live_ready) echo =live ;; *) echo "=$s" ;; esac ;;
    test/ui/*) echo app ;;
    test/e2e/media/*) echo media ;;
    test/e2e/faultllm.py|test/e2e/flaky.sh) echo =faults =late =longchat ;;
    test/e2e/stacks/*) echo =platform ;;
    # What every scenario runs on: a few that use the most of it.
    test/e2e/lib.sh|test/e2e/smoke.sh|test/e2e/ready.sh|test/vm/steps.sh|test/vm/vm.sh|test/vm/box.yaml|test/vm/modules.sh) echo =platform =roles =change ;;
    test/e2e/apps/*) echo =operator =change ;;
    test/e2e/console_check.py|test/e2e/vnc_check.py) echo =vms ;;
    test/e2e/add-test-users.sh|test/answers/*) echo system ;;
    test/*|site/*|Makefile|control-plane/ci/*|control-plane/cmd/garrison/eval.go) ;;
    schemas/*) echo apps ;;
    control-plane/cmd/*|control-plane/Dockerfile|templates/*.go) echo system agents apps ;;
    *_test.go|ui/test/*|*/testdata/*) ;;
    ui/*|control-plane/internal/home/*) echo app people ;;
    sandbox/*|templates/garrison-config/*) echo agents ;;
    templates/app/topic/*|templates/app/news/*) echo journeys ;;
    templates/app/storyboards/*|templates/app/channel/*) echo media ;;
    templates/app/*) echo apps ;;
    templates/unit-config/*) echo people apps ;;
    control-plane/internal/agentapi/speech*|control-plane/internal/agentapi/media*) echo media ;;
    control-plane/internal/agentapi/*|control-plane/internal/agents/*|control-plane/internal/sandbox/*|control-plane/internal/models/*|control-plane/internal/textcut/*|control-plane/internal/evalcheck/*) echo agents ;;
    control-plane/internal/evals/*) echo =chats ;;
    control-plane/internal/gateway/*) echo agents people ;;
    control-plane/internal/events/*) echo agents app ;;
    control-plane/internal/gitserver/*|control-plane/internal/changes/*|control-plane/internal/filecheck/*|control-plane/internal/hooks/*) echo people apps ;;
    control-plane/internal/runner/*|control-plane/internal/render/*|control-plane/internal/stack/*|control-plane/internal/health/*|control-plane/internal/cron/*|control-plane/internal/vms/*) echo apps ;;
    control-plane/internal/apply/*|control-plane/internal/storage/*) echo apps machines ;;
    control-plane/internal/gitops/*) echo apps machines system ;;
    control-plane/internal/certs/*|control-plane/internal/hostnames/*|control-plane/internal/gate/*|control-plane/internal/secrets/*) echo system apps people ;;
    control-plane/internal/system/*|control-plane/internal/dashboards/*|control-plane/internal/kube/*) echo system ;;
    garrison/buildkit/*|garrison/registry/*) echo apps ;;
    garrison/openebs/*) echo machines ;;
    garrison/*|install.sh|installer/*|host/*|files/*) echo system machines ;;
    *.md|LICENSE|.gitignore|.env.example) ;;
    *) echo all ;;
  esac
}

# changed_since REF: the files that differ from REF, those not committed and
# new ones too.
changed_since() { { git diff --name-only "$1"; git ls-files --others --exclude-standard; } | sort -u; }

# scenarios_of MODULE...: their scenarios, a line each, without BY_NAME.
scenarios_of() {
  local m s
  for m in "$@"; do
    [ -n "${MODULE[$m]:-}" ] || { echo "unknown module: $m (modules: ${MODULES[*]})" >&2; return 2; }
    for s in ${MODULE[$m]}; do [[ $BY_NAME == *" $s "* ]] || echo "$s"; done
  done
}

# choose: from paths on stdin, a line each: the scenarios to run, a line each,
# with CORE when there is any. On stderr, which modules and why.
choose() {
  local path t mods=" " alone=" " s all= why=()
  while IFS= read -r path; do
    for t in $(touched_by "$path"); do
      case $t in
        all) [ -n "$all" ] || why+=("everything: $path"); all=1 ;;
        =*)  [[ $BY_NAME$alone == *" ${t#=} "* ]] || alone+="${t#=} " ;;
        *)   [[ $mods == *" $t "* ]] || { mods+="$t "; why+=("$t: $path"); } ;;
      esac
    done
  done
  [ -z "$all" ] || mods=" ${MODULES[*]} "
  [ -n "${mods// /}${alone// /}" ] || return 0
  [ -z "${alone// /}" ] || why+=("by its own files:$alone")
  printf '  %s\n' "${why[@]}" >&2
  # shellcheck disable=SC2086
  { printf '%s\n' $CORE $alone; scenarios_of $mods; } | awk '!seen[$0]++'
}
