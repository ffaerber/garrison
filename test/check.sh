#!/usr/bin/env bash
# test/check.sh: what can be checked without a VM, in a minute: the Go code
# (gofmt, go vet, go test), the front end's tests, and that every shell script and Python test
# parses. `make check` runs it; test/vm/steps.sh is the test on machines.
set -uo pipefail
cd "$(dirname "${BASH_SOURCE[0]}")/.."
failed=0
fail() { echo "FAIL  $*"; failed=$((failed + 1)); }

echo "# shell scripts parse"
while IFS= read -r f; do
  bash -n "$f" 2>/dev/null || fail "$f does not parse: $(bash -n "$f" 2>&1 | head -1)"
done < <(git ls-files '*.sh'; git ls-files --others --exclude-standard '*.sh')

echo "# Python tests parse"
for f in test/ui/*.py test/vm/*.py; do
  [ -f "$f" ] || continue
  python3 -c 'import ast,sys; ast.parse(open(sys.argv[1]).read())' "$f" 2>/dev/null || fail "$f does not parse"
done

echo "# every scenario of the tree has its file and section"
for s in $(sed -n 's/^STEPS=(\(.*\))$/\1/p' test/vm/steps.sh); do
  case $s in base|install|login|deploy|team) ;; esac
  f=test/e2e/scenarios/$s.sh
  case $s in base|install) continue ;; esac
  [ -f "$f" ] || { case $s in ui|people|guided|threads|invites) [ -f "test/ui/$s.py" ] || fail "no test/ui/$s.py"; continue ;; esac; fail "no $f"; continue; }
  grep -q "^section_$s()" "$f" || fail "$f defines no section_$s"
done

echo "# every scenario has its module, and changes choose theirs"
bash test/vm/modules_test.sh || fail "test/vm/modules_test.sh"

echo "# the install image's part of Talos's configuration"
bash test/image_test.sh || fail "test/image_test.sh"

echo "# the configuration of a machine that joins"
bash test/join_test.sh || fail "test/join_test.sh"

echo "# why there is no certificate, without the DNS provider's credentials"
bash test/acme_error_test.sh || fail "test/acme_error_test.sh"

echo "# which disks a machine reports as unused"
bash test/spares_test.sh || fail "test/spares_test.sh"

echo "# the front end's tests (ui/)"
if command -v node >/dev/null; then node --test ui/test/*.test.js >/dev/null 2>&1 || fail "ui: node --test ui/test (npm run check in ui/)"
else docker run --rm -v "$PWD/ui:/ui:ro" -w /ui node:26-alpine node --test test/*.test.js >/dev/null 2>&1 || fail "ui: npm run check in ui/"; fi

echo "# Go: gofmt, vet, tests"
if [ "${GO:-}" = go ]; then gofmt_out=$(gofmt -l control-plane templates schemas); else
  gofmt_out=$(docker run --rm -u "$(id -u):$(id -g)" -v "$PWD:/src" -w /src golang:1.27-alpine gofmt -l control-plane templates schemas)
fi
[ -z "$gofmt_out" ] || fail "gofmt: $gofmt_out"
# What failed is shown: a test that fails only now and then is not seen
# again by running it once more.
go_out=$(mktemp)
make --no-print-directory test >"$go_out" 2>&1 || {
  fail "go vet or go test (make test)"
  grep -vE '^(ok|\?) ' "$go_out" | cut -c1-600 | tail -n 60
}
rm -f "$go_out"

echo
if [ $failed = 0 ]; then echo "all checks passed"; else echo "$failed check(s) failed"; fi
exit $((failed > 0))
