#!/usr/bin/env bash
# publish.sh: after a green run of everything (test/vm/steps.sh --all) of main, what
# the run showed becomes the walkthrough and the website: the pictures from
# the browser test (bin/ui-shots/ui), the installer's output
# (bin/install-output.log), the conversations the website replays (the agents'
# turns and the feed, bin/traces and bin/feed), and on the website's footer when and how much was
# tested. Committed onto the commit the run tested and pushed to main, it
# is published by .github/workflows/pages.yml (the website) and GitHub
# (docs/walkthrough/). Run by steps.sh; PUBLISH=0 skips it.
#
# Only a run of main's own commit publishes: a run of a branch, or of a main
# that moved on meanwhile, shows something else. Nothing is pushed when the
# pictures and the output are what main has already.
set -euo pipefail
ROOT=$(cd "$(dirname "$0")/../.." && pwd)
cd "$ROOT"
say() { echo "==> [$(date +%T)] $*"; }

tested=$(git rev-parse HEAD)
git fetch -q origin main
if [ "$tested" != "$(git rev-parse origin/main)" ]; then
  say "Publish: skipped, the run tested ${tested:0:12}, not main ($(git rev-parse --short=12 origin/main))"
  exit 0
fi
if [ -n "$(git status --porcelain -- docs/walkthrough site)" ]; then
  say "Publish: skipped, docs/walkthrough or site has changes of its own here"
  exit 0
fi
[ -d bin/ui-shots/ui ] || { say "Publish: skipped, no screenshots in bin/ui-shots/ui"; exit 0; }

python3 docs/walkthrough/make.py bin/ui-shots/ui bin/install-output.log
# The conversations the website replays, from the agents' turns
# and the feed of the run.
python3 docs/walkthrough/talks.py bin site/index.html
# The footer: when it was tested, and how much was green.
green=$(grep -c ': green' bin/steps.out 2>/dev/null || true)
total=$(grep -oE '^==> \[[0-9:]+\] [0-9.]+ [a-z0-9-]+: (green|failed)' bin/steps.out 2>/dev/null | awk '{print $4}' | sort -u | wc -l)
[ "$total" -gt 0 ] || total=$green
stamp="TESTED END TO END · $(date -u +%Y-%m-%d) · $total STEPS GREEN"
sed -i -E "s|<span data-tested>[^<]*</span>|<span data-tested>$stamp</span>|" site/index.html

if [ -z "$(git status --porcelain -- docs/walkthrough site)" ]; then
  say "Publish: nothing changed"
  exit 0
fi
git add -A docs/walkthrough site
git commit -q -m "Walkthrough and website from the green full run of ${tested:0:12}: its screenshots, the installer's output, $total steps green"
if git push -q origin HEAD:main; then
  say "Publish: pushed $(git rev-parse --short=12 HEAD) to main; the website follows (.github/workflows/pages.yml)"
else
  say "Publish: main moved on while it ran; nothing pushed (the commit is $(git rev-parse --short=12 HEAD) here)"
fi
