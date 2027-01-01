# shellcheck shell=bash
# photos: alice sends the commander a receipt in the chat (docs/pictures.md).
# First no model looks at pictures, and the agent says so instead of making
# something up. Then she chooses one on the Models page (SEES_MODEL, from
# test/vm/steps.sh, out of .env), and it knows the total. The picture is hers
# alone, and has lost where it was taken. The browser's part is
# test/ui/photos.py, in two parts (UI_PART).
section_photos() {
[ -n "${SEES_MODEL:-}" ] || { echo "skip  no SEES_MODEL: no model looks at pictures"; return 0; }
local cfg=$api/repos/garrison/config pr pic
llm() { git_api "" "$cfg/raw/llm/$1?ref=main"; }

echo "# nobody looks at pictures yet"
UI_PART=blind ui_run photos

echo "# a model that sees"
offered() { api_as alice /v1/models | python3 -c 'import json,sys; sys.exit(0 if sys.argv[1] in sum(json.load(sys.stdin)["offered"].values(), []) else 1)' "$SEES_MODEL"; }
check "the Models page offers it"          until_true 300 offered
api_send alice POST /v1/models/choice "$(python3 -c 'import json,sys; print(json.dumps({"default": sys.argv[1], "agents": {}, "sees": sys.argv[2]}))' \
  "$(llm providers.yaml | sed -n 's/^default: *"\{0,1\}\([^"]*\)"\{0,1\}.*/\1/p')" "$SEES_MODEL")" >/dev/null
pr=$(api_answer alice change)
check "alice chooses it, in one change"    test -n "$pr"
check "the install's admin approves it, alice merges it" lands "${pr:-0}"
sees() { api_as alice /v1/models | python3 -c 'import json,sys; sys.exit(0 if json.load(sys.stdin)["sees"]==sys.argv[1] else 1)' "$SEES_MODEL"; }
check "the Models page says so"            until_true 120 sees

KEEP_OUT=1 UI_PART=sees ui_run photos

echo "# whose picture it is"
pic=$(cat /var/tmp/garrison-ui/picture.txt 2>/dev/null)
pic_as() { api_as "$1" "${pic:-/none}" -o "$tmp/pic-$1" -w '%{http_code}'; }
check "alice may open it"                  test "$(pic_as alice)" = 200
check "a JPEG, without where it was taken" python3 -c 'import sys
d=open(sys.argv[1],"rb").read()
sys.exit(0 if d[:3]==b"\xff\xd8\xff" and b"Exif" not in d else 1)' "$tmp/pic-alice"
check "bob may not"                        test "$(pic_as bob)" = 404
check "nor who is not signed in"           test "$(web -o /dev/null -w '%{http_code}' "https://api.garrison.$DOMAIN${pic:-/none}")" != 200
}
