# Helpers the scenarios share (test/e2e/scenarios/), sourced by smoke.sh.

. /etc/garrison/install.env
ETC=/etc/garrison
# What the installation is trusted with: its own certificate and CA, and
# with Let's Encrypt the roots it issues under (install.sh).
TRUST=$ETC/trust.crt
[ -s "$TRUST" ] || TRUST=$ETC/tls.crt
STACKS=test/e2e/stacks
CTL="garrison"
failed=0

ok()   { printf 'ok    %s\n' "$1"; }
bad()  { printf 'FAIL  %s\n' "$1"; [ $# -gt 1 ] && printf '      %s\n' "$2"; failed=$((failed + 1)); }
check() {
  local name=$1 t0=$SECONDS; shift
  if out=$("$@" 2>&1); then ok "$name"; else bad "$name" "$(printf '%s' "$out" | tail -n 3)"; fi
  [ $((SECONDS - t0)) -lt 10 ] || printf 'slow  %4ds  %s\n' $((SECONDS - t0)) "$name"
}

# curl a hostname of the installation, verifying the installed certificate.
req() { local host=$1; shift; curl -sS --max-time 10 --cacert "$TRUST" --resolve "$host.$DOMAIN:443:127.0.0.1" "$@"; }

# Poll until a URL returns the wanted status code.
status_is() {
  local want=$1 host=$2 path=$3 got= deadline=$((SECONDS + ${4:-180}))
  while [ $SECONDS -lt $deadline ]; do
    got=$(req "$host" -o /dev/null -w '%{http_code}' "https://$host.$DOMAIN$path" 2>/dev/null)
    [ "$got" = "$want" ] && return 0
    sleep 3
  done
  echo "https://$host.$DOMAIN$path returned $got, want $want"; return 1
}

# grep ARGS: grep, which with -q reads its input to the end all the same. It
# would stop at its first hit and close the pipe; what writes into that fails
# then, and with pipefail (smoke.sh) `COMMAND | grep -q X` counted a hit as a
# miss, and as a pass where X must not be there. Its output goes to cat, as GNU
# grep stops at the first hit too when that is /dev/null.
grep() {
  local a args=() quiet= options=1 value=
  for a in "$@"; do
    if [ -n "$value" ]; then value= # of the -e before it
    elif [ -n "$options" ]; then
      case $a in
        --quiet|--silent) quiet=1; continue ;;
        --|"") options= ;;
        --*) ;;
        -*q*) quiet=1 a=${a//q/}; [ "$a" != - ] || continue; [[ $a != *e ]] || value=1 ;;
        -*e) value=1 ;;
        -*) ;;
        *) options= ;;
      esac
    fi
    args+=("$a")
  done
  [ -n "$quiet" ] || { command grep "$@"; return; }
  command grep "${args[@]}" | cat >/dev/null
  return "${PIPESTATUS[0]}"
}

# curl with every hostname of the installation pointed at this machine.
web() {
  # Every name of the installation is this machine, at any depth: the
  # platform's (git.garrison.<domain>) and the apps' (<name>.<unit>.<domain>).
  curl -sS --max-time 20 --cacert "$TRUST" --connect-to "::127.0.0.1:" "$@"
}

# sso_login JAR URL PASSWORD OUT [USER]: open URL, fill in the Keycloak login form
# it leads to, follow the redirects back. Prints the final status; body goes to OUT.
# It asks for a page, as a browser does: at a unit's own domain nothing else
# is led to the form.
sso_login() {
  local jar=$1 url=$2 password=$3 out=$4 user=${5:-$ADMIN_USER} form action landed origin
  form=$(web -L -H 'Accept: text/html' -c "$jar" -b "$jar" -w '\n%{http_code} %{url_effective}' "$url") || return 1
  landed=${form##*$'\n'} form=${form%$'\n'*}
  # Signed in already, by this jar's sessions: the request ends at the app,
  # not at Keycloak's form. A check retried after its sign-in lands here.
  origin=$(sed -E 's|^(https?://[^/]+).*|\1|' <<<"$url")
  if [[ ${landed#* } == "$origin"/* || ${landed#* } == "$origin" ]]; then
    printf '%s' "$form" > "$out"
    echo "${landed%% *}"
    return 0
  fi
  action=$(grep -o 'action="[^"]*"' <<<"$form" | head -n1 | sed 's/^action="//; s/"$//; s/&amp;/\&/g')
  [ -n "$action" ] || { echo "no login form behind $url"; return 1; }
  web -L -H 'Accept: text/html' -c "$jar" -b "$jar" -o "$out" -w '%{http_code}' \
    --data-urlencode "username=$user" --data-urlencode "password=$password" "$action"
}
tmp=$(mktemp -d)
trap 'stop_listening; rm -rf "$tmp"' EXIT
PASSWORD=$(cat $ETC/admin-password)

# After a reboot, give every pod of the platform time to come back before checking.
if [ -n "${WAIT_READY:-}" ]; then
  test/e2e/ready.sh "$WAIT_READY" || true
fi

# logs_since SINCE NAME: the logs of the platform's Deployment NAME since
# SINCE, a duration (15m) or a time (2026-11-21T10:00:00Z).
logs_since() {
  local flag=--since
  case $1 in *T*) flag=--since-time ;; esac
  kubectl --namespace garrison logs "deployment/$2" --all-containers "$flag=$1" 2>&1
}


# ---------- shared helpers ----------
TEST_PASSWORD=${TEST_PASSWORD:-12345678}   # alice and bob, see test/e2e/add-test-users.sh
# The Git server's API (docs/git.md) answers the platform's key, made of
# the admin password as gitserver.KeyFrom makes it.
git_key=$(python3 -c 'import hashlib,hmac,sys; print(hmac.new(sys.argv[1].encode(), b"garrison git v1", hashlib.sha256).hexdigest())' "${PASSWORD:-}")
# git_api AS ARGS...: call the Git server's API as the platform, a root
# admin, or, with a name, with exactly that account's rights (X-Garrison-As).
git_api() {
  local as=$1; shift
  web -H "Authorization: Bearer $git_key" ${as:+-H "X-Garrison-As: $as"} "$@"
}
# git_post AS URL JSON [CURL...]: POST JSON as AS; prints the status, the
# answer in $tmp/git-post.json.
git_post() {
  local as=$1 url=$2 body=$3; shift 3
  git_api "$as" -o "$tmp/git-post.json" -w '%{http_code}' -X POST -H 'Content-Type: application/json' -d "$body" "$@" "$url"
}
# jval EXPR: EXPR, Python on the JSON d read from stdin; "" if it fails.
jval() { python3 -c 'import json,sys
try:
    d=json.load(sys.stdin); v=eval(sys.argv[1])
except Exception: v=""
print("" if v is None else v)' "$@"; }
api=https://git.garrison.$DOMAIN/v1
# Every system stack is a repo of the unit garrison; traefik stands in for them.
repo=$api/repos/garrison/traefik
# make_unit NAME DESCRIPTION: the unit NAME with alice its first admin, as
# create_unit makes it for her; prints the status (200). The members sync
# then makes its config.
make_unit() {
  git_api "" -o /dev/null -w '%{http_code}' -X PUT -H 'Content-Type: application/json' \
    -d "$(python3 -c 'import json,sys; print(json.dumps({"description":sys.argv[1],"admins":["alice"],"members":[]}))' "$2")" "$api/units/$1"
}
# comments_of REPO_URL N: the comments on change N, as JSON: author, body.
comments_of() { git_api "" "$1/changes/$2" | python3 -c 'import json,sys; print(json.dumps(json.load(sys.stdin).get("comments") or []))'; }
# branch_sha REPO_URL NAME: the commit the branch NAME is at, or nothing.
branch_sha() { git_api "" "$1/branches" | python3 -c 'import json,sys; print(next((b["sha"] for b in json.load(sys.stdin) if b["name"]==sys.argv[1]), ""))' "$2" 2>/dev/null; }
# no_branch REPO_URL NAME: the repo has no branch NAME.
no_branch() { ! has_branch "$@"; }
# builds_of REPO_URL [SHA]: the repo's builds, newest first, as JSON: id,
# sha, branch, state; of SHA only if given.
builds_of() { git_api "" "$1/builds" | python3 -c 'import json,sys; print(json.dumps([b for b in json.load(sys.stdin) or [] if len(sys.argv) < 2 or b["sha"]==sys.argv[1]]))' ${2:+"$2"}; }
# image_of UNIT/REPO TAG: the status of the image's manifest in the
# registry (200: there), with a token the Git server signs for pulling it.
image_of() {
  local tok
  tok=$(git_api "" "https://git.garrison.$DOMAIN/registry/token?service=garrison+registry&scope=repository:$1:pull" | jval 'd["token"]')
  web -o /dev/null -w '%{http_code}' -H "Authorization: Bearer $tok" \
    -H 'Accept: application/vnd.oci.image.index.v1+json, application/vnd.oci.image.manifest.v1+json, application/vnd.docker.distribution.manifest.v2+json, application/vnd.docker.distribution.manifest.list.v2+json' \
    "https://git.garrison.$DOMAIN/v2/$1/manifests/$2"
}
# close_change REPO_URL N: the platform closes change N.
close_change() { git_api "" -o /dev/null -X PATCH -H 'Content-Type: application/json' -d '{"state":"closed"}' "$1/changes/$2"; }
# files_json FROM BRANCH MESSAGE PATH=FILE...: a commit's JSON: on BRANCH,
# made from FROM if it is new; a FILE of - deletes PATH.
files_json() {
  python3 -c '
import base64,json,sys
frm,branch,msg=sys.argv[1:4]
files=[]
for spec in sys.argv[4:]:
    path,_,file=spec.partition("=")
    files.append({"path":path,"delete":True} if file=="-" else {"path":path,"content":base64.b64encode(open(file,"rb").read()).decode()})
d={"branch":frm,"message":msg,"files":files}
if branch!=frm: d["new_branch"]=branch
print(json.dumps(d))' "$@"
}
# open_change AS REPO_URL BRANCH TITLE: AS opens a change of BRANCH into
# main; prints its number.
open_change() {
  [ "$(git_post "$1" "$2/changes" "$(json_obj "head=$3" base=main "title=$4")")" = 201 ] || { echo "cannot open a change of $3: $(head -c 300 "$tmp/git-post.json")" >&2; return 1; }
  jval 'd["number"]' < "$tmp/git-post.json"
}
# approve AS REPO_URL N: AS approves change N; prints the status (201).
approve() { git_post "$1" "$2/changes/$3/reviews" '{"state":"approved","body":"Looks right."}'; }
# merge_at AS REPO_URL N: AS merges change N; prints the status (200).
merge_at() { git_post "$1" "$2/changes/$3/merge" '{}'; }
# check_of REPO_URL N CONTEXT: "STATE DESCRIPTION" of the check CONTEXT on
# change N's head.
check_of() {
  local sha
  sha=$(git_api "" "$1/changes/$2" | jval 'd["head_sha"]')
  [ -n "$sha" ] && git_api "" "$1/checks/$sha" | python3 -c '
import json,sys
for c in json.load(sys.stdin) or []:
    if c["context"] == sys.argv[1]: print(c["state"], c.get("description","")); break' "$3"
}
# vm_url URL: URL with GATEWAY, this machine's gateway, which is the computer
# running a test VM, as its address (test/vm/steps.sh, .env).
vm_url() { echo "${1//GATEWAY/$(ip route | awk '/^default/ { print $3; exit }')}"; }
# until_true SECONDS COMMAND...: retry until the command succeeds.
until_true() {
  local deadline=$((SECONDS + $1)); shift
  until "$@" >/dev/null 2>&1; do [ $SECONDS -ge $deadline ] && return 1; sleep 3; done
}
# nothing_running: no agent is in the middle of a turn.
nothing_running() { [ "$(kubectl --namespace garrison exec -i deployment/postgres -- psql -U postgres -d garrison -tAc "SELECT count(*) FROM agent_traces WHERE status = 'running'" 2>/dev/null)" = 0 ]; }
# until_idle SECONDS QUIET CMD...: as until_true, but gives up too once no
# agent has been in a turn for QUIET seconds.
until_idle() {
  local deadline=$((SECONDS + $1)) quiet=$2 busy=$SECONDS; shift 2
  until "$@" >/dev/null 2>&1; do
    nothing_running || busy=$SECONDS
    [ $SECONDS -ge $deadline ] && return 1
    [ $((SECONDS - busy)) -ge "$quiet" ] && return 1
    sleep 3
  done
}
# The dashboard's feed, at garrison.<domain>. home_login WHO signs a person in
# to it; feed WHO PATH [CURL...] calls its API as them, signing them in
# first if this run has not: each scenario starts with no one signed in.
feed() {
  local who=$1 path=$2; shift 2
  [ -s "$tmp/home-$who.jar" ] || until_true 60 home_login "$who" || true
  web -b "$tmp/home-$who.jar" "$@" "https://garrison.$DOMAIN$path"
}
home_login() {
  sso_login "$tmp/home-$1.jar" "https://garrison.$DOMAIN/" "$TEST_PASSWORD" "$tmp/home-$1.html" "$1" >/dev/null 2>&1
  [ "$(web -b "$tmp/home-$1.jar" -o /dev/null -w '%{http_code}' "https://garrison.$DOMAIN/api/events?limit=1")" = 200 ]
}
# in_feed WHO QUERY CONDITION: the newest 500 events WHO sees, filtered by
# QUERY (e.g. ns=todo), hold one for which the Python CONDITION on e holds.
# Prints its ID.
in_feed() {
  feed "$1" "/api/events?limit=500&$2" | python3 -c '
import json,sys
cond = sys.argv[1]
for e in json.load(sys.stdin):
    for k in ("commit", "detail", "agent", "actor", "started_by", "link", "repo", "unit"):
        e.setdefault(k, ""); e.setdefault("pr", 0)
    if eval(cond, {}, {"e": e}):
        print(e["id"]); sys.exit(0)
sys.exit(1)' "$3"
}
# feed_mark WHO [QUERY]: the newest event WHO sees (with QUERY, e.g.
# ns=todo), 0 if none: where await_event starts, taken before the action.
feed_mark() {
  feed "$1" "/api/events?limit=1&${2:-}" | python3 -c 'import json,sys; e=json.load(sys.stdin); print(e[0]["id"] if e else 0)'
}
# await_event WHO QUERY SECONDS CONDITION [AFTER]: follow WHO's live feed
# (the dashboard's /api/stream, with QUERY) from the event AFTER (default:
# the newest now) until an event for which the Python CONDITION on e holds
# arrives, for up to SECONDS; print its ID. It returns the moment the event
# is recorded, and misses nothing recorded after AFTER. Without such an
# event it says which did arrive.
await_event() {
  local who=$1 q=$2 secs=$3 cond=$4 after=${5:-}
  [ -s "$tmp/home-$who.jar" ] || until_true 60 home_login "$who" || true
  [ -n "$after" ] || after=$(feed_mark "$who" "$q") || return 1
  python3 -c '
import json, subprocess, sys, time
cond, after, secs, url, cacert, jar = sys.argv[1], sys.argv[2], int(sys.argv[3]), sys.argv[4], sys.argv[5], sys.argv[6]
deadline, seen = time.time() + secs, []
while time.time() < deadline:
    # A stream ends now and then (the server lets it last 15 minutes): go
    # on from the last event it sent.
    curl = subprocess.Popen(["curl", "-sSN", "--cacert", cacert, "--connect-to", "::127.0.0.1:", "-b", jar,
                             "--max-time", str(max(1, int(deadline - time.time()))), url + "&after=" + after],
                            stdout=subprocess.PIPE, text=True)
    data = ""
    for line in curl.stdout:
        line = line.rstrip("\n")
        if line.startswith("data: "):
            data = line[6:]
        elif line == "" and data:
            e = json.loads(data); data = ""
            if not isinstance(e, dict) or "id" not in e:
                continue
            after = str(e["id"])
            for k in ("commit", "detail", "agent", "actor", "started_by", "link", "repo", "unit", "status", "key"):
                e.setdefault(k, "")
            e.setdefault("pr", 0)
            seen.append("%s %s %s" % (e["kind"], e["status"], e["title"][:80]))
            if eval(cond, {}, {"e": e}):
                curl.kill(); print(e["id"]); sys.exit(0)
    curl.wait()
    time.sleep(1)
print("no such event within %ds; the last of %d that came: %s" % (secs, len(seen), " | ".join(seen[-5:]) or "none"))
sys.exit(1)' "$cond" "$after" "$secs" "https://garrison.$DOMAIN/api/stream?$q" "$TRUST" "$tmp/home-$who.jar"
}
# in_feed_soon WHO QUERY SECONDS CONDITION: WHO's feed (with QUERY) holds
# an event for which CONDITION holds, or gets one within SECONDS: asked once,
# then waited for on the live feed from before asking, so nothing falls
# between. Prints its ID.
in_feed_soon() {
  local mark
  mark=$(feed_mark "$1" "$2") || return 1
  in_feed "$1" "$2" "$4" && return 0
  await_event "$1" "$2" "$3" "$4" "$mark"
}
# api_as WHO PATH [CURL...]: the API at api.garrison.<domain> as WHO, with the
# dashboard's sign-in, whose cookie holds for every name under the domain.
api_as() { local who=$1 path=$2; shift 2; feed "$who" "/api/events?limit=1" >/dev/null; web -b "$tmp/home-$who.jar" "$@" "https://api.garrison.$DOMAIN$path"; }
# json_obj KEY=VALUE...: a JSON object of each VALUE, a string, by its KEY.
json_obj() { python3 -c 'import json,sys; print(json.dumps(dict(a.split("=", 1) for a in sys.argv[1:])))' "$@"; }
# api_send WHO METHOD PATH [JSON]: WHO sends the API the JSON as the front
# end does from its page; prints the status, the answer in $tmp/api-WHO.json.
api_send() {
  local who=$1 method=$2 path=$3 body=${4:-}
  api_as "$who" "$path" -o "$tmp/api-$who.json" -w '%{http_code}' -X "$method" -H "Origin: https://app.garrison.$DOMAIN" \
    -H 'Content-Type: application/json' ${body:+--data-binary "$body"}
}
# set_secret WHO NS NAME VALUE: WHO sets the secret NAME of the unit NS, as
# on the Secrets page in the app; prints the status.
set_secret() { api_send "$1" PUT "/v1/secrets/$2/$3" "$(json_obj "value=$4")"; }
# chat_start WHO AGENT: WHO starts a chat with AGENT (<unit>/<agent>) in the
# app; prints its ID, empty if refused.
chat_start() {
  [ "$(api_send "$1" POST /v1/chats "$(json_obj agent="$2")")" = 201 ] && api_answer "$1" id
}
# chat_say WHO ID TEXT: WHO says TEXT in their chat ID and waits for the
# agent's answer, streamed back; prints the answer, fails if there is none.
# A turn still running in the chat (409) is followed to its end first. The
# whole stream is in $tmp/chat-WHO.sse. A 502 (the events database not
# reachable yet, as right after a boot) started no turn: sent again, for up
# to a minute.
chat_say() {
  local who=$1 id=$2 code tries=0
  while
    code=$(api_as "$who" "/v1/chats/$id/messages" --max-time "${ASK_WAIT:-900}" -o "$tmp/chat-$who.sse" -w '%{http_code}' -X POST \
      -H "Origin: https://app.garrison.$DOMAIN" -H 'Content-Type: application/json' --data-binary "$(json_obj text="$3")")
    [ "$code" = 502 ] && [ $((tries += 1)) -le 6 ]
  do sleep 10; done
  if [ "$code" = 409 ]; then
    chat_follow "$who" "$id" >/dev/null
    code=$(api_as "$who" "/v1/chats/$id/messages" --max-time "${ASK_WAIT:-900}" -o "$tmp/chat-$who.sse" -w '%{http_code}' -X POST \
      -H "Origin: https://app.garrison.$DOMAIN" -H 'Content-Type: application/json' --data-binary "$(json_obj text="$3")")
  fi
  [ "$code" = 200 ] || { echo "status $code: $(head -c 300 "$tmp/chat-$who.sse")" >&2; return 1; }
  chat_done "$tmp/chat-$who.sse"
}
# chat_next WHO: the next steps the agent offered after WHO's last answer
# (its done event's next), one per line.
chat_next() {
  python3 -c '
import json,sys
kind = ""
for line in open(sys.argv[1]):
    line = line.rstrip("\n")
    if line.startswith("event: "): kind = line[7:]
    elif line.startswith("data: ") and kind == "done":
        for step in json.loads(line[6:]).get("next") or []: print(step)' "$tmp/chat-$1.sse"
}
# chat_follow WHO ID: follows the turn running in WHO's chat ID to its end,
# as a page opened again does; prints its answer, nothing if none runs.
chat_follow() {
  local code
  code=$(api_as "$1" "/v1/chats/$2/turn" --max-time "${ASK_WAIT:-900}" -o "$tmp/chat-$1.sse" -w '%{http_code}' -H "Origin: https://app.garrison.$DOMAIN")
  [ "$code" = 200 ] && chat_done "$tmp/chat-$1.sse"
}
# chat_done FILE: the text of the done event of the stream in FILE; fails
# without one.
chat_done() {
  python3 -c '
import json,sys
kind, done = "", None
for line in open(sys.argv[1]):
    line = line.rstrip("\n")
    if line.startswith("event: "): kind = line[7:]
    elif line.startswith("data: ") and kind == "done": done = json.loads(line[6:])
if done is None: sys.exit(1)
print(done.get("text", ""))' "$1"
}
# api_answer WHO KEY: KEY of WHO's last answer (api_send).
api_answer() { python3 -c 'import json,sys; print(json.load(open(sys.argv[1])).get(sys.argv[2], ""))' "$tmp/api-$1.json" "$2"; }
# app_as WHO PATH [CURL...]: the front end at app.garrison.<domain>, as WHO.
app_as() { local who=$1 path=$2; shift 2; feed "$who" "/api/events?limit=1" >/dev/null; web -b "$tmp/home-$who.jar" "$@" "https://app.garrison.$DOMAIN$path"; }
# api_merged WHO UNIT REPO N: WHO merges change N through the API, as the
# front end does; it is merged.
api_merged() {
  api_as "$1" "/v1/changes/$2/$3/$4/merge" -X POST -H "Origin: https://app.garrison.$DOMAIN" | grep -q '"merged":true'
}
# not_in_feed WHO QUERY CONDITION: WHO's feed answers, and holds no such event.
not_in_feed() {
  feed "$1" "/api/events?limit=1" | python3 -c 'import json,sys; json.load(sys.stdin)' || return 1
  ! in_feed "$@" >/dev/null
}
# Listening: like a person with the app open, a scenario can follow
# someone's live feed for its whole length (listen WHO), every event they
# are told of collected in $tmp/heard-WHO, and ask afterwards what they were
# and were not told (heard, not_heard), once everything has settled
# (settled), and whether each event was well-formed (heard_valid). The
# stream says how far it has looked (": upto N"), so "not told" needs no
# fixed wait.
# listen WHO: collect WHO's live feed from now on, in the background, until
# the scenarios end; once is enough.
listen() {
  local who=$1 f=$tmp/heard-$1 mark
  [ -s "$f.pid" ] && kill -0 "$(cat "$f.pid")" 2>/dev/null && return 0
  [ -s "$tmp/home-$who.jar" ] || until_true 60 home_login "$who" || true
  mark=$(feed_mark "$who") || return 1
  : > "$f"
  python3 -c '
import json, subprocess, sys, time
after, url, cacert, jar, out = sys.argv[1:6]
while True:
    # A stream ends now and then: go on from where it was.
    curl = subprocess.Popen(["curl", "-sSN", "--cacert", cacert, "--connect-to", "::127.0.0.1:", "-b", jar, "--max-time", "900",
                             url + "?after=" + after], stdout=subprocess.PIPE, text=True)
    data = ""
    for line in curl.stdout:
        line = line.rstrip("\n")
        if line.startswith(": upto "):
            after = line[7:]
            with open(out, "a") as f: f.write(json.dumps({"upto": int(after)}) + "\n")
        elif line.startswith("data: "):
            data = line[6:]
        elif line == "" and data:
            e = json.loads(data); data = ""
            if isinstance(e, dict) and "id" in e:
                with open(out, "a") as f: f.write(json.dumps(e) + "\n")
    curl.wait()
    time.sleep(1)' "$mark" "https://garrison.$DOMAIN/api/stream" "$TRUST" "$tmp/home-$who.jar" "$f" >/dev/null 2>&1 &
  echo $! > "$f.pid"
  # It follows once the stream said how far it is.
  until_true 30 grep -q '"upto"' "$f"
}
# stop_listening: end every listen.
stop_listening() {
  local p
  for p in "$tmp"/heard-*.pid; do [ -s "$p" ] && kill "$(cat "$p")" 2>/dev/null; done
  pkill -f "$tmp/heard-" 2>/dev/null || true
}
# heard_py MODE WHO ARG...: the Python behind heard, not_heard and
# heard_valid, reading what listen collected.
heard_py() {
  python3 -c '
import json, re, sys, time
mode, path = sys.argv[1], sys.argv[2]
def heard():
    upto, es = 0, []
    for line in open(path):
        try: e = json.loads(line)
        except ValueError: continue
        if "upto" in e: upto = max(upto, e["upto"]); continue
        for k in ("commit", "detail", "agent", "actor", "started_by", "link", "repo", "unit", "status", "key", "audience"):
            e.setdefault(k, "")
        e.setdefault("pr", 0)
        es.append(e); upto = max(upto, e["id"])
    return upto, es
def told(es):
    return " | ".join("%s %s %s" % (e["kind"], e["status"], e["title"][:60]) for e in es[-5:]) or "nothing"
if mode == "heard":
    secs, cond = int(sys.argv[3]), sys.argv[4]
    deadline = time.time() + secs
    while True:
        upto, es = heard()
        for e in es:
            if eval(cond, {}, {"e": e}): print(e["id"]); sys.exit(0)
        if time.time() > deadline: break
        time.sleep(1)
    print("not told within %ds; the last of %d: %s" % (secs, len(es), told(es))); sys.exit(1)
if mode == "not_heard":
    cond, past = sys.argv[3], int(sys.argv[4])
    deadline = time.time() + 60
    while True:
        upto, es = heard()
        if upto >= past: break
        if time.time() > deadline: print("the stream got only up to %d, not %d" % (upto, past)); sys.exit(1)
        time.sleep(1)
    for e in es:
        if eval(cond, {}, {"e": e}): print("told: %s %s %s (%d)" % (e["kind"], e["status"], e["title"], e["id"])); sys.exit(1)
    sys.exit(0)
if mode == "valid":
    upto, es = heard()
    wrong, last = [], 0
    for e in es:
        why = []
        if not isinstance(e["id"], int) or e["id"] <= last: why.append("id %s after %d" % (e["id"], last))
        if e.get("source") not in ("git", "deployer", "gateway", "agents", "alerts", "home"): why.append("source %r" % e.get("source"))
        if not re.fullmatch(r"[a-z][a-z_-]*", e.get("kind") or ""): why.append("kind %r" % e.get("kind"))
        if e["status"] not in ("info", "ok", "running", "waiting", "failed", "refused"): why.append("status %r" % e["status"])
        if not (e.get("title") or "").strip(): why.append("no title")
        if not re.match(r"\d{4}-\d\d-\d\dT", e.get("at") or ""): why.append("at %r" % e.get("at"))
        if why: wrong.append("%s: %s" % (e.get("id"), ", ".join(why)))
        if isinstance(e["id"], int): last = max(last, e["id"])
    if wrong: print("; ".join(wrong[:5])); sys.exit(1)
    if not es: print("told nothing"); sys.exit(1)
    print(len(es))' "$1" "$tmp/heard-$2" "${@:3}"
}
# heard WHO SECONDS CONDITION: WHO was told, since listen, of an event for
# which the Python CONDITION on e holds, or is within SECONDS; prints its ID.
heard() { heard_py heard "$1" "$2" "$3"; }
# not_heard WHO CONDITION ID: WHO's stream has looked past event ID (as
# someone else saw it) and told WHO of no event for which CONDITION holds.
not_heard() { heard_py not_heard "$1" "$2" "$3"; }
# heard_valid WHO: every event WHO was told of is well-formed: IDs rising,
# a known source and status, a kind, a title and a time.
heard_valid() { heard_py valid "$1"; }
# settled [SECONDS] [QUIET]: the platform is quiet: no agent works anywhere
# (the API's /v1/running counts them all) and nothing was recorded for
# QUIET seconds (10), within SECONDS (600). Like waiting for queues to
# empty, it makes "and then nothing else happened" checkable.
settled() {
  local secs=${1:-600} quiet=${2:-10} deadline newest last since total
  deadline=$((SECONDS + secs)) last=-1 since=$SECONDS
  while [ $SECONDS -lt $deadline ]; do
    newest=$(feed_mark alice) || newest=-2
    total=$(api_as alice /v1/running | python3 -c 'import json,sys; print(json.load(sys.stdin).get("total", 0))' 2>/dev/null || echo 0)
    if [ "$newest" != "$last" ] || [ "${total:-0}" -gt 0 ]; then last=$newest since=$SECONDS; fi
    [ $((SECONDS - since)) -ge "$quiet" ] && return 0
    sleep 2
  done
  echo "not quiet within ${secs}s: event $last, $total agent(s) working"; return 1
}
# thread_has WHO ID CONDITION: the thread of event ID, as WHO sees it, holds
# an event for which CONDITION holds.
thread_has() {
  feed "$1" "/api/events/$2" | python3 -c '
import json,sys
cond = sys.argv[1]
for e in json.load(sys.stdin)["thread"]:
    e.setdefault("commit", ""); e.setdefault("pr", 0); e.setdefault("actor", "")
    if eval(cond, {}, {"e": e}): sys.exit(0)
sys.exit(1)' "$3"
}

# human_on NS: alice turns the human in the loop on in the unit NS, as on
# its page in the app (a new unit starts with it off), and its config says
# so at once.
human_on() {
  [ "$(api_send alice POST "/v1/units/$1/decide" '{"decide":"people"}')" = 200 ] &&
    git_api "" -f "$api/repos/$1/config/raw/autonomy.yaml" | grep -q '^decide: people'
}
# set_config NS PATH FILE|- [APPROVER]: alice proposes the file PATH of the
# unit NS's config as FILE, or its removal with -; APPROVER (by default
# the local admin, a root admin) approves it, and alice merges it once the
# approval check passes. Fails if a step does.
set_config() {
  local ns=$1 path=$2 file=$3 approver=${4:-} cfg=$api/repos/$1/config name branch verb=Set pr st i
  name=$(basename "$path" .yaml)
  branch="config-$name-$(date +%s%N | cut -c1-13)"
  [ "$file" = - ] && verb=Remove
  [ "$(git_post alice "$cfg/commits" "$(files_json main "$branch" "$verb $path" "$path=$file")")" = 201 ] || { echo "cannot write $path: $(head -c 300 "$tmp/git-post.json")"; return 1; }
  pr=$(open_change alice "$cfg" "$branch" "Set $path") || return 1
  [ "$(approve "$approver" "$cfg" "$pr")" = 201 ] || { echo "cannot approve #$pr: $(head -c 300 "$tmp/git-post.json")"; return 1; }
  for i in $(seq 60); do
    st=$(check_of "$cfg" "$pr" garrison/approval 2>/dev/null)
    case $st in success*) break ;; failure*) echo "approval: $st"; return 1 ;; esac
    sleep 2
  done
  # The approval check is posted again within seconds of an approval.
  for i in $(seq 15); do
    [ "$(merge_at alice "$cfg" "$pr")" = 200 ] && return 0
    sleep 2
  done
  echo "cannot merge #$pr ($st): $(head -c 300 "$tmp/git-post.json")"; return 1
}
# set_stack NS NAME FILE|- [APPROVER]: set_config for config/stacks/NAME.yaml.
set_stack() { set_config "$1" "stacks/$2.yaml" "$3" "${4:-}"; }
# ---------- apps: each environment a namespace, app-<unit>-<name> ----------
# applied_app UNIT/APP@ENV: the deployer has that environment deployed.
applied_app() { garrison applied | grep -q "^app $1 "; }
# app_ns STACK: the namespace of the environment STACK, <name>.<unit> (as
# web.todo, dev-web.todo), as render.NamespaceOf makes it.
app_ns() { case $1 in *.*) echo "app-${1#*.}-${1%%.*}" ;; *) echo "app-$1" ;; esac; }
# app_up STACK: whether the environment's namespace has its Deployments.
app_up() { [ -n "$(kubectl --namespace "$(app_ns "$1")" get deployments --output name 2>/dev/null)" ]; }
# app_gone STACK: whether the environment's Deployments are gone. Its
# namespace stays, with its Secrets.
app_gone() { ! app_up "$1"; }
# app_secret STACK NAME: whether the environment has the Secret NAME.
app_secret() { kubectl --namespace "$(app_ns "$1")" get secret "$2" >/dev/null 2>&1; }
# in_app STACK SERVICE COMMAND...: runs COMMAND in the service's pod.
in_app() { local st=$1 svc=$2; shift 2; kubectl --namespace "$(app_ns "$st")" exec -i "deployment/$svc" -- "$@"; }
# app_crashes STACK SERVICE: whether the service's container ended in an error.
app_crashes() {
  kubectl --namespace "$(app_ns "$1")" get pods --selector "garrison.io/service=$2" --output json 2>/dev/null | python3 -c '
import json, sys
for p in json.load(sys.stdin)["items"]:
    if p["status"].get("reason") == "Terminated":
        continue  # ended as the machine restarted
    for c in p["status"].get("containerStatuses") or []:
        for t in ((c.get("lastState") or {}).get("terminated"), (c.get("state") or {}).get("terminated")):
            if t and t.get("exitCode", 0) != 0:
                sys.exit(0)
sys.exit(1)'
}
# app_claim STACK SERVICE CLAIM VOLUME PATH: whether the service mounts the
# claim at PATH, bound to the OpenEBS volume VOLUME (its ZFSVolume).
app_claim() {
  local pv
  pv=$(kubectl --namespace "$(app_ns "$1")" get pvc "$3" -o jsonpath='{.status.phase} {.spec.volumeName}') || return 1
  [ "$pv" = "Bound $4" ] || { echo "claim $3: $pv"; return 1; }
  [ "$(kubectl get pv "$4" -o jsonpath='{.spec.csi.volumeHandle}')" = "$4" ] || return 1
  kubectl --namespace "$(app_ns "$1")" get deployment "$2" --output json | python3 -c '
import json, sys
spec = json.load(sys.stdin)["spec"]["template"]["spec"]
claims = {v["name"]: v["persistentVolumeClaim"]["claimName"] for v in spec.get("volumes", []) if "persistentVolumeClaim" in v}
sys.exit(0 if any(claims.get(m["name"]) == sys.argv[1] and m["mountPath"] == sys.argv[2] for m in spec["containers"][0].get("volumeMounts", [])) else 1)' "$3" "$5"
}

# stack_objects NAME: what the platform's stack NAME has in the cluster.
stack_objects() { kubectl --namespace garrison get all --selector "garrison.io/stack=$1" --output name 2>/dev/null; }
smoke_running() { [ "$(kubectl --namespace garrison get deployment smoke -o jsonpath='{.status.readyReplicas}' 2>/dev/null)" = 1 ]; }
smoke_gone()    { [ -z "$(stack_objects smoke)" ]; }
deployer_image() { kubectl --namespace garrison get deployment deployer -o jsonpath='{.spec.template.spec.containers[0].image}'; }
json() { curl -sS --max-time 20 --cacert "$TRUST" --resolve "git.garrison.$DOMAIN:443:127.0.0.1" -u "$ADMIN_USER:$PASSWORD" "$@"; }
# grafana_api USER ARGS...: call Grafana with a signed-in person's session, or,
# with "", as the local installer account.
grafana_api() {
  local as=$1; shift
  if [ -n "$as" ]; then web -b "$tmp/grafana-$as.jar" "$@"; else web -u "installer:$PASSWORD" "$@"; fi
}
# poll SECONDS PATTERN URL: until the installer's GET of URL matches PATTERN.
poll() {
  local deadline=$((SECONDS + $1)) out=
  while [ $SECONDS -lt $deadline ]; do
    out=$(grafana_api "" "$3" 2>&1)
    grep -Eq "$2" <<<"$out" && return 0
    sleep 5
  done
  echo "$out" | cut -c1-300; return 1
}
g=https://grafana.garrison.$DOMAIN

# sys_curl ARGS...: curl from a pod on the system network (Grafana's), which
# reaches the platform's services as they reach each other.
sys_curl() { kubectl --namespace garrison exec -i deployment/grafana -- curl "$@"; }
# mcp_calls SINCE PERSON: the tools the gateway ran for PERSON, as "mcp: PERSON: TOOL".
mcp_calls() { logs_since "$1" gateway | grep -oE "mcp: $2: [a-z0-9._-]+/[a-z0-9-]+: [a-z_]+" | sed -E 's#: [^ ]+/[^ ]+: #: #' | sort -u; }
# mcp ARGS...: the gateway's MCP endpoint, which only the system network reaches.
mcp() { sys_curl -sS --max-time 20 "$@" http://gateway:8080/mcp; }
# agents_api ARGS... PATH: the agent service, which only the system network reaches.
agents_api() {
  local path=${!#}
  sys_curl -sS --max-time 20 "${@:1:$#-1}" "http://agents:8070$path"
}
# said_to WHO TEXT...: an agent told WHO something holding every TEXT, in one
# of WHO's chats in the app (where follow-ups, welcomes and routines'
# questions go).
said_to() {
  local who=$1 id; shift
  api_send "$who" GET /v1/chats >/dev/null || return 1
  for id in $(python3 -c 'import json,sys; [print(c["id"]) for c in json.load(open(sys.argv[1]))]' "$tmp/api-$who.json"); do
    api_send "$who" GET "/v1/chats/$id" >/dev/null
    python3 -c '
import json,sys
ms = json.load(open(sys.argv[1]))["messages"]
sys.exit(0 if any(m["role"] == "agent" and all(t in m["text"] for t in sys.argv[2:]) for m in ms) else 1)' "$tmp/api-$who.json" "$@" && return 0
  done
  return 1
}
# ask_agent UNIT PERSON QUESTION [AGENT]: asks an agent, the operator by
# default, about the unit UNIT and prints its answer, as PERSON does in the
# app (ask_app).
ask_agent() { ask_app "$@"; }
# ask_app UNIT PERSON QUESTION [AGENT]: as PERSON asks in the app. A unit's
# own agents are asked as UNIT/AGENT, on its page; the Garrison-wide ones
# (the commander, the operator) beside every page, so a question for them
# names UNIT if it does not already. PERSON's chat with the agent goes on
# from one question to the next, as a conversation does (its id in
# $tmp/talk-PERSON-UNIT-AGENT). Fails if PERSON may not talk to it.
ask_app() {
  local ns=$1 who=$2 question=$3 name=${4:-operator} agent file id
  agent=$(app_agent "$who" "$ns" "$name") || { echo "$who may not talk to $name in $ns" >&2; return 1; }
  if [ "${agent%%/*}" != "$ns" ] && ! grep -qw "$ns" <<<"$question"; then
    question="In the unit $ns: $question"
  fi
  file=$tmp/talk-$who-$ns-$name
  id=$(cat "$file" 2>/dev/null)
  if [ -z "$id" ]; then
    id=$(chat_start "$who" "$agent") && [ -n "$id" ] || return 1
    echo "$id" > "$file"
  fi
  ASK_WAIT=${ASK_WAIT:-360} chat_say "$who" "$id" "$question"
}
# app_agent WHO UNIT NAME: the id of the agent NAME that WHO may talk to
# about UNIT in the app: UNIT/NAME among the unit's, else the Garrison-wide
# one; fails if neither is offered to WHO.
app_agent() {
  local list
  for list in "/v1/chats/agents?unit=$2" /v1/chats/agents; do
    [ "$(api_send "$1" GET "$list")" = 200 ] || continue
    python3 -c '
import json,sys
ids=[a["id"] for a in json.load(open(sys.argv[1])) if a["name"] == sys.argv[2]]
if not ids: sys.exit(1)
print(ids[0])' "$tmp/api-$1.json" "$3" && return 0
  done
  return 1
}
# ---------- sections ----------
# system: the stacks the installer deploys are up and safe.

# app_by_agents UNIT PERSON BRIEF READY [ROUNDS]: PERSON asks for an app in
# words, the file BRIEF (test/apps/), and the unit's agents write, merge and
# deploy it, as a unit with the human in the loop off does. READY is a
# command that says what is still missing, one line each, and succeeds
# once the app is there; while it fails, PERSON says so and asks again, up
# to ROUNDS times (2). Each round waits up to 40 minutes, and no longer once
# no agent has worked for ten: what they made then stands, built and
# deployed, and nobody goes on unasked. Garrison has no
# example app of its own: its agents make them.
app_by_agents() {
  local ns=$1 who=$2 brief=$3 ready=$4 rounds=${5:-2} r missing
  ASK_WAIT=1800 ask_agent "$ns" "$who" "$(cat "$brief")
You have everything you need; do not ask back. Tell me when it is online." >/dev/null
  for r in $(seq 0 "$rounds"); do
    until_idle 2400 600 "$ready" && return 0
    missing=$("$ready" 2>&1 | head -n 20)
    echo "      round $r, still missing: $missing"
    [ "$r" -lt "$rounds" ] || break
    ASK_WAIT=1800 ask_agent "$ns" "$who" "It is not done yet. What I see:
$missing
Please finish it as I asked, then tell me." >/dev/null
  done
  return 1
}
# render_app TEMPLATE UNIT REPO DIR: the app template as create_repo writes it
# for UNIT/REPO, into DIR, and the stack its README shows into DIR.stack.yaml
# (empty if it shows none, as svelte-web's: its stack is the API's).
render_app() {
  local template=$1; shift
  rm -rf "$3" && cp -r "templates/app/$template" "$3" || return 1
  find "$3" -name '*.tmpl' -exec sh -c 'mv "$1" "${1%.tmpl}"' _ {} \;
  find "$3" -type f -exec sed -i "s/{{unit}}/$1/g; s/{{repo}}/$2/g" {} +
  python3 -c '
import re,sys
m = re.search(r"```yaml\n(.*?)```", open(sys.argv[1]).read(), re.S)
print(m.group(1) if m else "", end="")' "$3/README.md" > "$3.stack.yaml"
}


# ---------- talking to the agents of todo ----------
hp=$api/repos/todo
# talk_setup: what the scenarios that talk to the agents of todo share:
# everyone signed in, and grants.yaml and routines.yaml of todo/config as
# they are on main, for a scenario to add to. Fails without an LLM key.
talk_setup() {
echo "# talking to the agent of todo"
if [ ! -s $ETC/llm-api-key ]; then
  echo "skip  no LLM key in $ETC/llm-api-key"
  return 1
fi
hp=$api/repos/todo
for u in alice bob carol; do
  check "$u signs in to the app" until_true 120 home_login $u
done
git_api "" -f "$hp/config/raw/grants.yaml" > "$tmp/grants.yaml" 2>/dev/null || : > "$tmp/grants.yaml"
git_api "" -f "$hp/config/raw/routines.yaml" > "$tmp/routines.yaml" 2>/dev/null || : > "$tmp/routines.yaml"
}
# make_branch AS REPO_URL NAME [FROM]: AS makes the branch NAME of the repo at
# REPO_URL from FROM (main), and it exists.
make_branch() {
  local as=$1 repo=$2 name=$3 from=${4:-main}
  git_post "$as" "$repo/branches" "$(json_obj "name=$name" "from=$from")" >/dev/null || true
  until_true 60 has_branch "$repo" "$name"
}
# has_branch REPO_URL NAME: the repo has the branch NAME.
has_branch() { git_api "" "$1/branches" | python3 -c 'import json,sys; sys.exit(0 if any(b["name"]==sys.argv[1] for b in json.load(sys.stdin)) else 1)' "$2"; }
# changes_py REPO STATE CODE: CODE, Python, on the changes cs of todo/REPO
# in STATE (open, merged, closed, all), sys.argv[1:] the rest.
changes_py() { local r=$1 st=$2 code=$3; shift 3; git_api "" "$hp/$r/changes?state=$st" | python3 -c "import json,sys; cs=json.load(sys.stdin) or []
$code" "$@"; }
# newest_pr REPO AUTHOR [AFTER]: the newest open pull request of todo/REPO by AUTHOR, numbered above AFTER.
newest_pr() {
  changes_py "$1" open 'n=[c["number"] for c in cs if c["author"]==sys.argv[1] and c["number"] > int(sys.argv[2])]; print(max(n) if n else "")' "$2" "${3:-0}"
}
# newest_any_pr REPO AUTHOR AFTER: as newest_pr, merged and closed ones too.
newest_any_pr() {
  changes_py "$1" all 'n=[c["number"] for c in cs if c["author"]==sys.argv[1] and c["number"] > int(sys.argv[2])]; print(max(n) if n else "")' "$2" "$3"
}
last_pr() { changes_py "$1" all 'print(max([c["number"] for c in cs], default=0))'; }
head_sha() { git_api "" "$hp/$1/changes/$2" | jval 'd["head_sha"]'; }
# roster REF: members.yaml of todo/config at REF, as "admins=a,b members=c".
roster() {
  git_api "" "$hp/config/raw/members.yaml?ref=$1" | python3 -c '
import sys,yaml
d=yaml.safe_load(sys.stdin) or {}
print("admins=" + ",".join(sorted(d.get("admins") or [])) + " members=" + ",".join(sorted(d.get("members") or [])))'
}
approval() { check_of "$hp/config" "$1" garrison/approval; }
approval_is() { approval "$1" | grep -q "^$2"; }
review() { approve "$2" "$hp/$1" "$3"; }
merge() { merge_at "$2" "$hp/$1" "$3"; }
# merges REPO USER PR [REVIEWER]: USER merges, retrying while the approval
# check is posted again after an approval, and while its build runs; REVIEWER, if given, approves
# again now and then, in case the head moved.
merges() {
  local code i=0 building=0
  while [ $i -lt 15 ] && [ $building -lt 450 ]; do
    i=$((i + 1))
    code=$(merge "$1" "$2" "$3")
    [ "$code" = 200 ] && return 0
    grep -q "its build has not ended" "$tmp/git-post.json" && { i=$((i - 1)); building=$((building + 1)); sleep 2; continue; }
    [ "$code" = 409 ] && [ -n "${4:-}" ] && [ $((i % 5)) = 0 ] && review "$1" "$4" "$3" >/dev/null
    sleep 2
  done
  echo "      $2's merge of #$3: $code: $(head -c 300 "$tmp/git-post.json")"
  return 1
}
team_has() {
  git_api "" "$api/units/todo" | python3 -c 'import json,sys; sys.exit(0 if sys.argv[2] in (json.load(sys.stdin).get(sys.argv[1]) or []) else 1)' "$1" "$2"
}
# The agents are garrison's: alice, a root admin, proposes them in
# garrison/config, and another root admin approves them. todo gives them
# rights and routines in its own config (grants.yaml, routines.yaml).
gc=$api/repos/garrison/config
gc_approval() { check_of "$gc" "$1" garrison/approval; }
gc_approval_is() { gc_approval "$1" | grep -q "^$2"; }
# lands PR: the local admin, a root admin, approves garrison/config's pull
# request PR, and alice merges it once the approval check passes.
lands() {
  [ "$(approve "" "$gc" "$1")" = 201 ] &&
    until_true 90 gc_approval_is "$1" success &&
    until_true 30 merged_now alice "$gc" "$1"
}
# merged_now AS REPO_URL N: AS merges change N, now.
merged_now() { [ "$(merge_at "$1" "$2" "$3")" = 200 ]; }
# add_agent BRANCH NAME TOOLS DESCRIPTION PROMPT [SKILLS] [SKILL_FILE...]:
# alice proposes agents/NAME in garrison/config, with the shared skills
# SKILLS (comma-separated) and the files skills/... given as PATH=FILE;
# prints the pull request's number.
add_agent() {
  local branch=$1 name=$2 tools=$3 desc=$4 prompt=$5 skills=${6:-} specs=() spec
  printf 'description: %s\ntools: [%s]\n' "$desc" "$tools" > "$tmp/agent-$name.yaml"
  [ -n "$skills" ] && printf 'skills: [%s]\n' "$skills" >> "$tmp/agent-$name.yaml"
  printf '%s\n' "$prompt" > "$tmp/prompt-$name.md"
  specs=("agents/$name/agent.yaml=$tmp/agent-$name.yaml" "agents/$name/prompt.md=$tmp/prompt-$name.md")
  shift 6 2>/dev/null || shift $#
  for spec in "$@"; do specs+=("$spec"); done
  git_post alice "$gc/commits" "$(files_json main "$branch" "Add the $name agent" "${specs[@]}")" >/dev/null
  open_change alice "$gc" "$branch" "Add the $name agent"
}
# png_size REPO PATH REF: WIDTHxHEIGHT of a PNG in todo/REPO at REF, or none.
png_size() {
  git_api "" "$hp/$1/raw/$2?ref=$3" | python3 -c '
import struct,sys
d=sys.stdin.buffer.read()[:24]  # all of it: closing early fails the download
print("%dx%d" % struct.unpack(">II", d[16:24]) if d[1:4] == b"PNG" else "none")'
}
# pr_with REPO PERSON AFTER PATH: the open pull request of todo/REPO by
# PERSON, numbered above AFTER, that adds PATH, and its head commit.
pr_with() {
  local n
  for n in $(changes_py "$1" open '[print(c["number"]) for c in cs if c["author"]==sys.argv[1] and c["number"] > int(sys.argv[2])]' "$2" "$3"); do
    if git_api "" "$hp/$1/changes/$n/files" | grep -q "\"path\":\"$4\""; then
      echo "$n $(head_sha "$1" "$n")"
      return 0
    fi
  done
  return 1
}
# refused_only SINCE PERSON TOOL WHY: every call of TOOL by PERSON since SINCE
# was refused with WHY (also true if the agent did not try at all).
refused_only() {
  logs_since "$1" gateway | grep "mcp: $2: [^ ]*: $3" | grep -v "$4" | grep -q . && return 1
  return 0
}
# has_agent ID [PERSON]: the app offers PERSON (bob) the agent ID,
# <unit>/<agent>, to talk to: among the unit's, or the Garrison-wide ones.
has_agent() {
  local who=${2:-bob}
  [ "$(api_send "$who" GET "/v1/chats/agents?unit=${1%%/*}")" = 200 ] && grep -q "\"id\":\"$1\"" "$tmp/api-$who.json" && return 0
  [ "$(api_send "$who" GET /v1/chats/agents)" = 200 ] && grep -q "\"name\":\"${1#*/}\"" "$tmp/api-$who.json"
}
can_push() { git_api "$1" "$hp/web" | jval 'd["level"]' | grep -qx 'write\|admin'; }
cannot_push() { ! can_push "$1"; }

# set_file REPO BRANCH PATH FILE MESSAGE: alice writes FILE to PATH on BRANCH
# of todo/REPO, directly (she may, on every branch but a protected main);
# prints the status (201).
set_file() { git_post alice "$hp/$1/commits" "$(files_json "$2" "$2" "$5" "$3=$4")"; }
# to_main REPO PATH FILE MESSAGE: FILE lands on main of todo/REPO as main
# takes it: alice proposes it, carol approves, alice merges.
to_main() {
  local branch=land-$(date +%s%N | cut -c1-13) n code i
  code=$(git_post alice "$hp/$1/commits" "$(files_json main "$branch" "$4" "$2=$3")")
  [ "$code" = 201 ] || { echo "      the file: $code $(head -c 300 "$tmp/git-post.json")"; return 1; }
  n=$(open_change alice "$hp/$1" "$branch" "$4") || { echo "      no change"; return 1; }
  code=$(review "$1" carol "$n")
  [ "$code" = 201 ] || { echo "      carol's review of #$n: $code"; return 1; }
  merges "$1" alice "$n" carol
}
# green_main REPO_URL TITLE PATH=FILE...: alice proposes files for main of a
# repo of hers and has them merged once the build passed; true when they are.
green_main() {
  local repo=$1 title=$2 branch n; shift 2
  branch=green-$(date +%s%N | cut -c1-13)
  [ "$(git_post alice "$repo/commits" "$(files_json main "$branch" "$title" "$@")")" = 201 ] || { echo "      the files: $(head -c 300 "$tmp/git-post.json")"; return 1; }
  n=$(open_change alice "$repo" "$branch" "$title") || { echo "      no change"; return 1; }
  git_api alice -o /dev/null -X PATCH -H 'Content-Type: application/json' -d '{"auto":true}' "$repo/changes/$n"
  until_true 900 change_is "$repo" "$n" merged || { echo "      #$n: $(git_api "" "$repo/changes/$n" | head -c 600)"; return 1; }
}
# change_is REPO_URL N STATE: change N is open, closed or merged.
change_is() { [ "$(git_api "" "$1/changes/$2" | jval 'd["state"]')" = "$3" ]; }
# propose_config BRANCH TITLE PATH=FILE...: alice proposes files in todo/config
# (or $REPO, e.g. $gc); prints the pull request's number.
propose_config() {
  local branch=$1 title=$2 repo=${REPO:-$hp/config}; shift 2
  git_post alice "$repo/commits" "$(files_json main "$branch" "$title" "$@")" >/dev/null
  open_change alice "$repo" "$branch" "$title"
}
has_account() { git_api "" "$api/accounts/$1" | jval 'd["kind"]' | grep -qx agent; }
# label_value V: V as a label value, as the agent service writes it on a
# sandbox's pod (sandbox.labelValue): other characters become _.
label_value() { printf '%s' "$1" | sed -E 's/[^A-Za-z0-9._-]+/_/g; s/^[_.-]+//; s/[_.-]+$//' | cut -c1-63; }
# sandbox_of AGENT CHAT: the running sandbox pod of AGENT for CHAT, the
# agent service's name of a chat (talk_chat gives an app chat's).
sandbox_of() {
  kubectl --namespace garrison-sandboxes get pods --field-selector status.phase=Running --output name \
    --selector "garrison.sandbox=true,garrison.agent=$(label_value "$1"),garrison.chat=$(label_value "$2")" | head -n1 | sed 's#^pod/##'
}
# talk_chat WHO UNIT NAME: the agent service's chat of WHO's app chat with
# NAME about UNIT, as ask_app keeps it: app:<id>.
talk_chat() { echo "app:$(cat "$tmp/talk-$1-$2-$3" 2>/dev/null)"; }
# in_sandbox POD COMMAND...: runs COMMAND in a sandbox, as the agent would.
in_sandbox() { local pod=$1; shift; kubectl --namespace garrison-sandboxes exec -i "$pod" -- "$@"; }
# sandbox_image: the sandbox image the agent service runs.
sandbox_image() {
  kubectl --namespace garrison get deployment agents -o jsonpath='{.spec.template.spec.containers[0].args}' |
    grep -oE "git\.garrison\.$DOMAIN/garrison/sandbox:[A-Za-z0-9._-]+" | head -n1
}
# agent_image AGENT: the image AGENT's sandboxes run, once it is built from
# the packages of its agent.yaml (agentapi/images.go).
agent_image() {
  kubectl --namespace garrison exec -i deployment/postgres -- psql -U postgres -d garrison -tAc "SELECT image FROM agent_images WHERE agent = '$1'" 2>/dev/null
}
# check_namespace: garrison-check, for the tests' own pods, with the pull
# secret of the platform's images.
check_namespace() {
  kubectl get namespace garrison-check >/dev/null 2>&1 || kubectl create namespace garrison-check >/dev/null
  kubectl --namespace garrison-check get secret registry-pull >/dev/null 2>&1 ||
    kubectl --namespace garrison get secret registry-pull -o json |
      python3 -c 'import json,sys; s=json.load(sys.stdin); s["metadata"]={"name":"registry-pull"}; print(json.dumps(s))' |
      kubectl --namespace garrison-check apply -f - >/dev/null
}
# image_pod NAME [-g] [-d] [-a AGENT] [-v HOST:PATH] -- COMMAND...: runs COMMAND
# in a pod of the sandbox image in garrison-check, or with -a of AGENT's own,
# under gVisor with -g, with the folder HOST read-only at PATH with -v. It prints the output and is gone
# after, or with -d is left running in the background.
# The pod gets a copy of HOST: a mount made here, as the scenarios'
# of a library, is in the box alone, and the pod found an empty folder.
image_pod() {
  local name=$1 runtime= detach= vol= image= overrides copy=; shift
  while [ "$1" != -- ]; do
    case $1 in -g) runtime=gvisor ;; -d) detach=1 ;; -v) vol=$2; shift ;; -a) image=$(agent_image "$2"); shift ;; esac
    shift
  done
  shift
  [ -n "$image" ] || image=$(sandbox_image)
  check_namespace
  if [ -n "$vol" ]; then
    copy=/var/tmp/pod-$name
    rm -rf "$copy" && cp -r "${vol%%:*}" "$copy" || return 1
    vol=/var/lib/garrison-tests/tmp/pod-$name:${vol#*:}
  fi
  overrides=$(python3 - "$name" "$image" "$runtime" "$vol" "$@" <<'PY'
import json, sys
name, image, runtime, vol, cmd = sys.argv[1], sys.argv[2], sys.argv[3], sys.argv[4], sys.argv[5:]
c = {"name": name, "image": image, "command": cmd}
spec = {"containers": [c], "imagePullSecrets": [{"name": "registry-pull"}], "automountServiceAccountToken": False, "restartPolicy": "Never"}
if runtime:
    spec["runtimeClassName"] = runtime
    c["securityContext"] = {"runAsUser": 0}
if vol:
    host, path = vol.split(":", 1)
    c["volumeMounts"] = [{"name": "v", "mountPath": path, "readOnly": True}]
    spec["volumes"] = [{"name": "v", "hostPath": {"path": host}}]
print(json.dumps({"spec": spec}))
PY
)
  if [ -n "$detach" ]; then
    kubectl --namespace garrison-check run "$name" --image "$image" --restart Never --overrides "$overrides" >/dev/null &&
      kubectl --namespace garrison-check wait --for=condition=Ready "pod/$name" --timeout 600s >/dev/null
  else
    # Not kubectl run -i: it attaches once the container runs, and loses
    # what a short command printed before. The pod's log keeps it all.
    local rc=1 phase
    kubectl --namespace garrison-check delete pod "$name" --ignore-not-found --wait >/dev/null
    kubectl --namespace garrison-check run "$name" --image "$image" --restart Never --overrides "$overrides" >/dev/null
    for _ in $(seq 300); do
      phase=$(kubectl --namespace garrison-check get pod "$name" -o jsonpath='{.status.phase}' 2>/dev/null)
      case $phase in Succeeded) rc=0; break ;; Failed) break ;; esac
      sleep 2
    done
    kubectl --namespace garrison-check logs "pod/$name" 2>&1
    kubectl --namespace garrison-check delete pod "$name" --wait=false >/dev/null 2>&1
    [ -z "$copy" ] || rm -rf "$copy"
    return $rc
  fi
}

# ui_run NAME: the browser scenario test/ui/NAME.py, its checks counted with
# the others.
# see WHO PAGE TEXT: with UI=1, WHO opens PAGE (a path of the app, e.g.
# /inbox) in the browser and finds TEXT there: what an API check found, as
# the app shows it (test/ui/see.py). Without UI, nothing: the API checks
# stand alone, and a run is quicker.
see() {
  [ "${UI:-}" = 1 ] || return 0
  local out
  out=$(SEE_WHO=$1 SEE_PAGE=$2 SEE_TEXT=$3 KEEP_OUT=1 test/ui/run.sh see 2>&1)
  if grep -q '^all checks passed' <<<"$out"; then
    echo "ok    the app shows it: $1 on $2"
  else
    echo "FAIL  the app shows it: $1 on $2: $3"
    grep -E '^(FAIL|      )' <<<"$out" | head -4
    failed=$((failed + 1))
  fi
}
ui_run() {
  echo "# the browser scenario $1 (test/ui/$1.py), in Playwright's Chromium"
  test/ui/run.sh "$1" 2>"$tmp/ui.err" | tee "$tmp/ui.out" || true
  local n
  n=$(grep -c '^FAIL' "$tmp/ui.out" || true)
  # done() prints one of these last; without it the script broke off.
  grep -Eq '^(all checks passed|[0-9]+ check\(s\) failed)' "$tmp/ui.out" ||
    { echo "FAIL  the browser scenario $1 ran to the end"; tail -15 "$tmp/ui.err"; n=$((n + 1)); }
  failed=$((failed + n))
}
