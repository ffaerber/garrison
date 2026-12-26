#!/usr/bin/env bash
# modules_test.sh: every scenario has one module, every tracked file a place
# in touched_by, and changes choose what they should (test/vm/modules.sh).
set -uo pipefail
cd "$(dirname "${BASH_SOURCE[0]}")/../.."
. test/vm/modules.sh
failed=0
fail() { echo "FAIL  $*"; failed=1; }
eval "$(grep -E '^(STEPS|FIXTURES)=' test/vm/steps.sh)"
for s in "${STEPS[@]}"; do
  [[ $FIXTURES == *" $s "* ]] && continue
  n=0; for m in "${MODULES[@]}"; do [[ " ${MODULE[$m]} " == *" $s "* ]] && n=$((n + 1)); done
  [ $n = 1 ] || fail "$s is in $n modules (test/vm/modules.sh)"
done
for m in "${MODULES[@]}"; do for s in ${MODULE[$m]}; do [[ " ${STEPS[*]} " == *" $s "* ]] || fail "$m names $s, which is no step"; done; done
# A name a file gives that is no step would fail the run late.
while IFS= read -r f; do
  for t in $(touched_by "$f"); do
    case $t in all) ;; =*) [[ " ${STEPS[*]} " == *" ${t#=} "* ]] || fail "$f touches ${t#=}, which is no step" ;; *) [ -n "${MODULE[$t]:-}" ] || fail "$f touches $t, which is no module" ;; esac
  done
done < <(git ls-files)
# chosen PATH...: what these files choose, on one line.
chosen() { printf '%s\n' "$@" | choose 2>/dev/null | tr '\n' ' '; }
is() { [ "$1" = "$2" ] || fail "$3: got '$1', want '$2'"; }
is "$(chosen docs/spec.md README.md)" "" "docs choose nothing"
is "$(chosen test/e2e/scenarios/roles.sh)" "deploy crud roles " "a scenario's file chooses it"
[[ " $(chosen control-plane/internal/gitserver/api.go) " == *" roles "* ]] || fail "the Git server chooses people"
[[ " $(chosen control-plane/internal/gitserver/api.go) " != *" media "* ]] || fail "the Git server chooses no media"
[[ " $(chosen some/new/file) " == *" reboot "* ]] || fail "an unknown file chooses everything"
[[ " $(chosen some/new/file) " != *" animalfacts "* ]] || fail "animalfacts runs only by name"
is "$(chosen test/e2e/scenarios/animalfacts.sh)" "" "its own file does not choose it either"
# What steps.sh calls of vm.sh is there: a shell script says so only when it
# gets to the line.
for f in $(grep -ohE '\bvm_[a-z_]+\b' test/vm/steps.sh test/vm/vm.sh | sort -u); do
  grep -qE "^$f\(\)" test/vm/vm.sh test/vm/steps.sh || fail "$f is called in test/vm and defined nowhere"
done
exit $failed
