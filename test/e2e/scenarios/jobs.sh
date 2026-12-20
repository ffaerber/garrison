# shellcheck shell=bash
# jobs: the scripts the deployer runs at a deploy, and once. todo's stack
# gets two jobs, in its database's container: its schema before the
# rollout, a note after it. A new version of todo's app rolls out between
# them; a job that fails stops the rollout, and the version before keeps
# running until it is fixed; a migration's run step changes the data once,
# also across a restart of the deployer. Every run is in the feed. The jobs
# write to a table of their own, garrison_jobs, so the test needs nothing of
# the app the agents wrote but its Postgres. No LLM. From the fixture team.
section_jobs() {
echo "# todo's stack gets jobs: one before each rollout, one after"
local st=todo.todo ns db web before_sha mark i
ns=$(app_ns $st)
# Its database: the Deployment that runs Postgres; its app: the entry point.
db=$(kubectl --namespace "$ns" get deployments --output jsonpath='{range .items[*]}{.metadata.name} {.spec.template.spec.containers[0].image}{"\n"}{end}' | awk '$2 ~ /postgres/ { print $1; exit }')
git_api "" "$hp/config/raw/stacks/todo.yaml?ref=main" > "$tmp/todo-before.yaml"
web=$(awk '/^entrypoint:/ { print $2 }' "$tmp/todo-before.yaml")
check "todo has a database"                test -n "$db"
check "and an entry point"                 test -n "$web"
no_jobs() { ! grep -q '^jobs:' "$tmp/todo-before.yaml"; }
check "its stack has no jobs yet"          no_jobs

# sql QUERY: QUERY in todo's database, as its pod's own user, unaligned.
sql() { in_app $st "$db" sh -c 'psql -v ON_ERROR_STOP=1 -U "${POSTGRES_USER:-postgres}" -d "${POSTGRES_DB:-${POSTGRES_USER:-postgres}}" -Atc "$0"' "$1"; }
# A job's script: psql to the database, as its service is set up (the
# official image's POSTGRES_* variables), running the SQL of its env.
local psql='export PGPASSWORD="${POSTGRES_PASSWORD:-$(cat "${POSTGRES_PASSWORD_FILE:-/dev/null}")}"; exec psql -v ON_ERROR_STOP=1 -h "$PGHOST" -U "${POSTGRES_USER:-postgres}" -d "${POSTGRES_DB:-${POSTGRES_USER:-postgres}}" -c "$SQL"'
# with_jobs [EXTRA]: todo's stack as it was, with the jobs schema and note,
# and EXTRA jobs (YAML lines, indented by two) before them.
with_jobs() {
  sed -e '$a\' "$tmp/todo-before.yaml"   # its last line may lack its newline
  cat <<YAML
jobs:
${1:-}  schema:
    service: $db
    env:
      PGHOST: $db
      SQL: "CREATE TABLE IF NOT EXISTS garrison_jobs (job text, commit text, at timestamptz DEFAULT clock_timestamp()); INSERT INTO garrison_jobs (job) VALUES ('schema')"
    command: [sh, -c, '$psql']
  note:
    service: $db
    when: after
    env:
      PGHOST: $db
      SQL: "INSERT INTO garrison_jobs (job) VALUES ('after')"
    command: [sh, -c, '$psql']
YAML
}
with_jobs > "$tmp/todo-jobs.yaml"
mark=$(feed_mark alice ns=todo)
check "a root admin approves todo's jobs, alice merges" set_stack todo todo "$tmp/todo-jobs.yaml"
# ran NAME WHEN: the feed's condition for the job NAME of todo's main that
# ran WHEN (before, after) the rollout.
ran() { echo "e['kind'] == 'job' and e['status'] == 'ok' and 'job $1 of todo.todo ran $2 the rollout' in e['title']"; }
check "the job before runs, in the feed"   await_event alice ns=todo 600 "$(ran schema before)" "$mark"
check "the job after it too"               await_event alice ns=todo 600 "$(ran note after)" "$mark"
in_order() { [ "$(sql "SELECT string_agg(job, ',' ORDER BY at) FROM garrison_jobs")" = schema,after ]; }
check "they wrote in that order"           until_true 60 in_order

echo "# a new version of todo's app: the job before runs before it rolls out, the one after once it is ready"
before_sha=$(branch_sha "$hp/app" main)
printf 'The deployer runs jobs around each rollout.\n' > "$tmp/JOBS.md"
check "alice's change lands, carol approved it" to_main app JOBS.md "$tmp/JOBS.md" "Note the jobs"
head_built() { local sha; sha=$(branch_sha "$hp/app" main) && [ -n "$sha" ] && [ "$sha" != "$before_sha" ] && garrison applied | grep -q "^app todo/todo@main $st ${sha:0:12}"; }
check "it is built and deployed"           until_true 1200 head_built
check "the app's new copies are ready"     kubectl --namespace "$ns" rollout status "deployment/$web" --timeout 300s
# rolled_between: the newest pod of the app was made after the last
# schema, and the last note after it was ready (to the second).
rolled_between() {
  local schema note made
  schema=$(sql "SELECT extract(epoch FROM max(at))::bigint FROM garrison_jobs WHERE job = 'schema'")
  note=$(sql "SELECT extract(epoch FROM max(at))::bigint FROM garrison_jobs WHERE job = 'after'")
  made=$(kubectl --namespace "$ns" get pods --selector "garrison.io/service=$web" --output jsonpath='{range .items[*]}{.metadata.creationTimestamp}{"\n"}{end}' | sort | tail -1)
  made=$(date -d "$made" +%s)
  echo "schema $schema, the app's pod $made, note $note"
  [ -n "$schema" ] && [ -n "$note" ] && [ "$schema" -le "$made" ] && [ "$made" -le "$note" ]
}
check "schema, then the new pods, then the note" until_true 120 rolled_between
twice() { [ "$(sql "SELECT count(*) FROM garrison_jobs WHERE job = 'schema'")" -ge 2 ]; }
check "the job before ran twice by now"    twice

echo "# a job before that fails stops the rollout; the version before keeps running"
with_jobs "  check:
    service: $db
    command: [sh, -c, 'echo the check found old rows >&2; exit 3']
" > "$tmp/todo-failing.yaml"
mark=$(feed_mark alice ns=todo)
check "a failing job is merged"            set_stack todo todo "$tmp/todo-failing.yaml"
local failed="e['kind'] == 'job' and e['status'] == 'failed' and 'job check of todo.todo failed before the rollout' in e['title'] and 'keeps running' in e['title']"
check "it fails, in the feed"              await_event alice ns=todo 600 "$failed" "$mark"
check "with its log"                       in_feed alice ns=todo "$failed and 'the check found old rows' in e.get('detail', '')"
local good_sha
good_sha=$(branch_sha "$hp/app" main)
before_sha=$good_sha
mark=$(feed_mark alice ns=todo)
printf 'The deployer runs jobs around each rollout.\nA failing one stops it.\n' > "$tmp/JOBS.md"
check "another change of the app lands"    to_main app JOBS.md "$tmp/JOBS.md" "Note what a failing job does"
# built: main's new head has its image, every build of it succeeded.
built() {
  local sha; sha=$(branch_sha "$hp/app" main) && [ -n "$sha" ] && [ "$sha" != "$good_sha" ] &&
    builds_of "$hp/app" "$sha" | python3 -c 'import json,sys; b=json.load(sys.stdin); sys.exit(0 if b and all(x["state"] == "success" for x in b) else 1)'
}
check "its image is built"                 until_true 1200 built
check "the job fails for it too"           await_event alice ns=todo 300 "$failed" "$mark"
still_good() { garrison applied | grep -q "^app todo/todo@main $st ${good_sha:0:12}"; }
check "the version before still runs"      still_good
# not_again: no new failure of the job within a minute, four syncs.
not_again() { local m; m=$(feed_mark alice ns=todo); sleep 60; ! in_feed alice ns=todo "$failed and e['id'] > $m"; }
check "and is not tried at every sync"     not_again
check "a root admin approves the fix, alice merges" set_stack todo todo "$tmp/todo-jobs.yaml"
before_sha=$good_sha
check "the new version rolls out"          until_true 600 head_built

echo "# a migration changes the data once, after a snapshot"
cat > "$tmp/once.yaml" <<YAML
steps:
  - run:
      stack: todo
      service: $db
      env:
        PGHOST: $db
        SQL: "INSERT INTO garrison_jobs (job) VALUES ('once')"
      command: [sh, -c, '$psql']
YAML
mark=$(feed_mark alice ns=todo)
check "a root admin approves the migration, alice merges" set_config todo migrations/once.yaml "$tmp/once.yaml"
check "it is done, in the feed"            await_event alice ns=todo 600 "e['kind'] == 'migration' and e['status'] == 'ok' and 'migrations/once.yaml done' in e['title'] and 'after the snapshot deploy-' in e.get('detail', '')" "$mark"
check "its job too, with the snapshot first" in_feed alice ns=todo "e['kind'] == 'job' and e['status'] == 'ok' and 'migrations/once.yaml step 1 of todo.todo ran once, after a snapshot' in e['title']"
once() { [ "$(sql "SELECT count(*) FROM garrison_jobs WHERE job = 'once'")" = "$1" ]; }
check "the data changed once"              once 1
mark=$(feed_mark alice ns=todo)
kubectl --namespace garrison rollout restart deployment/deployer >/dev/null
check "the deployer starts again"          kubectl --namespace garrison rollout status deployment/deployer --timeout 300s
check "it goes through the migration again" await_event alice ns=todo 600 "e['kind'] == 'migration' and e['status'] == 'ok' and 'migrations/once.yaml done' in e['title']" "$mark"
check "and knows its run step ran"         in_feed alice ns=todo "e['kind'] == 'migration' and e['status'] == 'ok' and 'ran sh already' in e.get('detail', '')"
check "the data changed only once"         once 1
}
