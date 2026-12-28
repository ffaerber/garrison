# shellcheck shell=bash
# films: a rough wish, answered from a blueprint and built (docs/blueprints.md).
# alice, in no unit besides garrison, tells the commander "I want to watch
# some movies"; it answers with a plan, in her words, and builds nothing
# before her yes; then the operator makes the unit and its two apps from the
# blueprint media. Checked by what runs: Jellyfin and the file browser, both
# behind the sign-in, on one library, which Jellyfin only reads. A film put
# there with the file browser is found by Jellyfin and played back. From the
# fixture models.
section_films() {
echo "# alice wants to watch films"
if [ ! -s $ETC/llm-api-key ]; then
  echo "skip  no LLM key in $ETC/llm-api-key"
  return 0
fi
local cid answer unit since cfg st u pv jf id code got want
# units_now: the units there are, in one line.
units_now() { git_api "" "$api/units" | python3 -c 'import json,sys; print(" ".join(sorted(o["name"] for o in json.load(sys.stdin))))'; }
# film_unit: the unit, of any name, that has a stack with Jellyfin; prints
# it and the stack's name.
film_unit() {
  local u f
  for u in $(units_now); do
    [ "$u" != garrison ] || continue
    for f in $(git_api "" "$api/repos/$u/config/tree?ref=main" 2>/dev/null | python3 -c 'import json,sys; [print(e["path"].removeprefix("stacks/")) for e in json.load(sys.stdin) if e["type"] == "file" and e["path"].startswith("stacks/") and e["path"].endswith(".yaml")]' 2>/dev/null); do
      grep -q 'jellyfin/jellyfin:' <<<"$(git_api "" "$api/repos/$u/config/raw/stacks/$f?ref=main")" && { echo "$u ${f%.yaml}"; return 0; }
    done
  done
  return 1
}
since=$(date -u +%Y-%m-%dT%H:%M:%SZ)
units=$(units_now)
cid=$(chat_start alice garrison/commander)
check "alice starts a chat with the commander" test -n "$cid"
answer=$(chat_say alice "${cid:-0}" "I want to watch some movies. How can we do that?")
check "it looks for how this is done here" grep -q "mcp: alice: read_blueprint" <<<"$(mcp_calls "$since" alice)"
check "it answers"                         test -n "$answer"
if ! grep -qi jellyfin <<<"$answer"; then
  # It may ask first; the plan then comes with the next answer.
  answer=$(chat_say alice "${cid:-0}" "Only I add films, my partner just watches. I have about 80 films on a disk, some 400 GB. What would I get?")
fi
check "with a plan that names what it is"  grep -qi jellyfin <<<"$answer"
check "and how a TV gets to it"            grep -qiE 'TV.*browser|browser.*TV' <<<"$(tr '\n' ' ' <<<"$answer")"
check "nothing is made before her yes"     test "$(units_now)" = "$units"

echo "# on her yes the agents build it"
answer=$(ASK_WAIT=1500 chat_say alice "${cid:-0}" "Only I add films; my partner just watches. Yes, that sounds good. Please do it.")
if ! until_true 300 film_unit >/dev/null; then
  printf 'retry nothing was built; it said: %s\n' "$(head -c 400 <<<"$answer" | tr '\n' ' ')"
  answer=$(ASK_WAIT=1500 chat_say alice "${cid:-0}" "Please go ahead now: hand it to garrison/operator with ask_agent, mode answer, the task \"Build the blueprint media\". Only I add films.")
fi
read -r unit st <<<"$(until_true 300 film_unit >/dev/null && film_unit)"
check "a unit has Jellyfin"                test -n "$unit"
check "the operator read how to build it"  grep -qE "mcp: alice: [a-z0-9-]+/operator: read_blueprint" <<<"$(logs_since "$since" gateway)"
cfg=$api/repos/${unit:-none}/config
# films_missing: what is not deployed yet.
films_missing() {
  local a out=
  for a in "$st" filebrowser; do applied_app "$unit/$a@main" || out="$out $a"; done
  [ -z "$out" ] || { echo "not deployed:$out"; return 1; }
}
if ! until_true 600 films_missing >/dev/null; then
  echo "      $(films_missing)"
  answer=$(ASK_WAIT=1500 chat_say alice "${cid:-0}" "I cannot open all of it yet ($(films_missing)). Please have the operator finish it, merged and running.")
fi
check "the player and the file browser are deployed" until_true 600 films_missing
check "as the blueprint has them, versions included" grep -q "image: jellyfin/jellyfin:$(sed -n 's/.*jellyfin\/jellyfin://p' templates/garrison-config/blueprints/media/stacks/jellyfin.yaml)" <<<"$(git_api "" "$cfg/raw/stacks/$st.yaml?ref=main")"
check "the player asks for a sign-in"      status_is 302 "$st.$unit" / 180
check "the file browser too"               status_is 302 "filebrowser.$unit" / 180
# The operator may take longer than the commander waits; its answer then
# comes into the chat by itself.
check "alice is told where"                until_true 600 said_to alice "filebrowser.$unit.$DOMAIN"

echo "# a film put into the library plays"
# jf METHOD PATH [JSON]: Jellyfin's API, from inside its own pod; its token,
# once there is one, in \$jft.
jft=
jf() {
  in_app "$st.$unit" server curl -sS --max-time 60 -X "$1" -H 'Content-Type: application/json' \
    -H "Authorization: MediaBrowser Client=\"test\", Device=\"test\", DeviceId=\"test\", Version=\"1\"${jft:+, Token=\"$jft\"}" ${3:+--data-binary "$3"} "http://127.0.0.1:8096$2" </dev/null
}
jf_healthy() { [ "$(jf GET /health)" = Healthy ]; }
check "Jellyfin is healthy"                until_true 180 jf_healthy
# Ten seconds of a test picture, made by Jellyfin's own ffmpeg.
in_app "$st.$unit" server sh -c '/usr/lib/jellyfin-ffmpeg/ffmpeg -loglevel error -y -f lavfi -i testsrc2=duration=10:size=640x360:rate=24 -f lavfi -i sine=duration=10 -c:v libx264 -pix_fmt yuv420p -c:a aac -movflags +faststart /tmp/film.mp4 && cat /tmp/film.mp4' </dev/null > "$tmp/film.mp4"
want=$(sha256sum < "$tmp/film.mp4")
check "there is a film to try"             test "$(stat -c %s "$tmp/film.mp4")" -gt 100000
# Into the library as people do it, on the file browser's page: a file
# piped into the pod by kubectl exec was cut off at 192 KB.
fb=https://filebrowser.$unit.$DOMAIN/api/files
films_login() {
  sso_login "$tmp/films-$1.jar" "https://filebrowser.$unit.$DOMAIN/" "$TEST_PASSWORD" "$tmp/films-$1.html" "$1" >/dev/null 2>&1
  web -b "$tmp/films-$1.jar" "https://filebrowser.$unit.$DOMAIN/api/me" | grep -q "\"username\":\"$1\""
}
# films_put WHO FILE: WHO uploads the film as FILE; prints the status.
films_put() {
  web -b "$tmp/films-$1.jar" -H 'X-Requested-With: XMLHttpRequest' -o /dev/null -w '%{http_code}' -X POST --data-binary "@$tmp/film.mp4" "$fb/upload?path=films/Test%20Card%20(2026)/$2"
}
check "alice opens the file browser"       until_true 120 films_login alice
for d in films 'films/Test%20Card%20(2026)'; do
  web -b "$tmp/films-alice.jar" -H 'X-Requested-With: XMLHttpRequest' -o /dev/null -X POST "$fb/mkdir?path=$d"
done
check "she uploads the film"               test "$(films_put alice 'Test%20Card%20(2026).mp4')" = 201
check "bob opens it too"                   until_true 120 films_login bob
check "but only she adds films"            test "$(films_put bob 'Bobs%20film.mp4')" = 403
cannot_write() { ! in_app "$st.$unit" server sh -c 'touch /media/x' </dev/null 2>/dev/null; }
check "the player cannot write there"      cannot_write
# What alice does on Jellyfin's first page.
pw=$(openssl rand -hex 12)
jf POST /Startup/Configuration '{"UICulture":"en-US","MetadataCountryCode":"US","PreferredMetadataLanguage":"en"}' >/dev/null
jf GET /Startup/User >/dev/null
jf POST /Startup/User "$(json_obj Name=alice "Password=$pw")" >/dev/null
jf POST /Startup/Complete >/dev/null
jft=$(jf POST /Users/AuthenticateByName "$(json_obj Username=alice "Pw=$pw")" | python3 -c 'import json,sys; print(json.load(sys.stdin)["AccessToken"])' 2>/dev/null)
check "alice sets Jellyfin up"             test -n "$jft"
jf POST '/Library/VirtualFolders?name=Films&collectionType=movies&refreshLibrary=true' '{"LibraryOptions":{"PathInfos":[{"Path":"/media/films"}]}}' >/dev/null
film_id() { jf GET '/Items?IncludeItemTypes=Movie&Recursive=true' | python3 -c 'import json,sys; print(next(i["Id"] for i in json.load(sys.stdin)["Items"] if i["Name"].startswith("Test Card")))' 2>/dev/null; }
check "the film is in the library"         until_true 120 film_id
id=$(film_id)
got=$(jf GET "/Videos/${id:-none}/stream?static=true" | sha256sum)
check "and plays, whole"                   test "$got" = "$want"
[ $failed -eq 0 ] || printf 'note  it said: %s\n' "$(head -c 800 <<<"$answer" | tr '\n' ' ')"
}
