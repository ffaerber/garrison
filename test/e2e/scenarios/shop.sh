# shellcheck shell=bash
# shop: a hobby becomes a small business (docs/stories.md, S10; the blueprint
# business). alice tells the commander that she wants to sell what she dries;
# it answers with a plan, says what is not possible yet, and builds nothing
# before her yes. Then the agents make the unit, the file browser and the
# website, which they write. She uploads a photo as her phone made it, with
# the place in it, and has it put on the site: there the place is gone, and
# nothing else of the library can be reached. The herald writes the blog's
# first post, which waits for her. Checked by what runs. From the fixture
# models.
section_shop() {
echo "# alice wants to sell what she dries"
[ -s $ETC/llm-api-key ] || { echo "skip  no LLM key in $ETC/llm-api-key"; return 0; }
local cid answer said yes unit since units site fb n src dir line
units_now() { git_api "" "$api/units" | python3 -c 'import json,sys; print(" ".join(sorted(o["name"] for o in json.load(sys.stdin))))'; }
plain() { tr '\n' ' ' <<<"$1"; }
since=$(date -u +%Y-%m-%dT%H:%M:%SZ)
units=$(units_now)
cid=$(chat_start alice garrison/commander)
check "alice starts a chat with the commander" test -n "$cid"
# tell TEXT: alice says TEXT there, and the answer is in $answer.
tell() { answer=$(ASK_WAIT=2400 chat_say alice "${cid:-0}" "$1"); }
tell "I have a freeze dryer now, and I want to sell dried fruit and sweets. Can you help me with a website?"
check "it looks for how this is done here" grep -q "mcp: alice: read_blueprint" <<<"$(mcp_calls "$since" alice)"
said=$answer
if ! grep -qi photo <<<"$answer" || ! grep -qiE 'order|pay' <<<"$answer"; then
  tell "It is called Frostberry, and I do it alone. What would I get, and what would it not do?"
  said="$said $answer"
fi
check "the plan has her photos in it"      grep -qi photo <<<"$said"
check "and says that nobody can order or pay there" grep -qiE '(order|pay)' <<<"$said"
check "nothing is made before her yes"     test "$(units_now)" = "$units"

echo "# on her yes the agents build it"
yes="Its name is Frostberry, I work alone, and only I should see it for now. I begin with freeze-dried strawberries, 50 g for 6.90 euros, nothing in it but strawberries."
tell "$yes Yes, please do it."
# shop_unit: the new unit that has a website and a file browser deployed.
shop_unit() {
  local u
  for u in $(units_now); do
    grep -qw "$u" <<<"$units" && continue
    applied_app "$u/filebrowser@main" && applied_app "$u/web@main" && { echo "$u"; return 0; }
  done
  return 1
}
if ! until_true 900 shop_unit >/dev/null; then
  printf 'retry it is not all there; it said: %s\n' "$(head -c 500 <<<"$(plain "$answer")")"
  tell "I cannot open it all yet. Please go on: hand garrison/operator the task \"Build the blueprint business\" with ask_agent, mode answer. $yes It should be merged and running."
fi
check "a unit has the website and the file browser" until_true 1200 shop_unit
unit=$(shop_unit)
[ -n "$unit" ] || { printf 'note  units: %s; it said: %s\n' "$(units_now)" "$(head -c 800 <<<"$(plain "$answer")")"; return 0; }
site=https://$unit.$DOMAIN
check "nobody sees the site without an account" status_is 302 "$unit" / 180
# shop_login WHO: WHO signs in to the site and the file browser.
shop_login() { sso_login "$tmp/shop-$1.jar" "$site/" "$TEST_PASSWORD" "$tmp/shop-$1.html" "$1" >/dev/null 2>&1 && sso_login "$tmp/shop-$1.jar" "https://filebrowser.$unit.$DOMAIN/" "$TEST_PASSWORD" "$tmp/shop-fb.html" "$1" >/dev/null 2>&1; }
page() { web -b "$tmp/shop-alice.jar" -L "$@"; }
check "alice opens it"                     until_true 180 shop_login alice
# She said that only she should see it: an account alone opens neither.
shop_login bob || true
bob_gets() { [ "$(web -b "$tmp/shop-bob.jar" -o /dev/null -w '%{http_code}' "$1")" = 403 ]; }
check "bob, who has an account, does not get in" until_true 60 bob_gets "$site/"
check "nor to her photos"                  until_true 60 bob_gets "https://filebrowser.$unit.$DOMAIN/"
# shows WORD...: the start page, or a page it links to, has every WORD.
shows() {
  page "$site/" > "$tmp/shop.html"
  python3 -c 'import re,sys; print("\n".join(sorted({h for h in re.findall(r"href=[\"\x27]?(/[^\"\x27 >#?]*)", open(sys.argv[1]).read()) if not h.startswith("//")})[:30]))' "$tmp/shop.html" | while read -r h; do [ -z "$h" ] || page "$site$h"; done >> "$tmp/shop.html"
  for w in "$@"; do grep -qiF -- "$w" "$tmp/shop.html" || return 1; done
}
check "with her name and the strawberries" until_true 300 shows Frostberry strawberr
check "and their price"                    shows 6.90
loads_others() { python3 -c 'import re,sys
t=open(sys.argv[1]).read()
bad=[u for u in re.findall(r"(?:src|href)=[\"\x27]?(https?://[^\"\x27 >]+)", t) if re.search(r"(?:src=[\"\x27]?|<link[^>]*href=[\"\x27]?)"+re.escape(u), t) and sys.argv[2] not in u]
print(bad); sys.exit(1 if bad else 0)' "$tmp/shop.html" "$DOMAIN"; }
check "it loads nothing from other sites"  loads_others

echo "# a photo from her phone"
fb=https://filebrowser.$unit.$DOMAIN/api/files
put() { web -b "$tmp/shop-alice.jar" -H 'X-Requested-With: XMLHttpRequest' -o /dev/null -w '%{http_code}' -X POST --data-binary "@$1" "$fb/upload?path=$2"; }
mkdir -p "$tmp/photo"
# Its output is the picture: a folder of the box is read-only in the pod.
image_pod phone -a designer -- sh -c 'ffmpeg -loglevel quiet -f lavfi -i testsrc2=size=3000x2000,format=yuvj420p -frames:v 1 -c:v mjpeg -f image2pipe - 2>/dev/null | base64' | base64 -d > "$tmp/photo/a.jpg"
# As a phone writes it: the place in the Exif, here as words to look for.
python3 -c 'import struct,sys
b=open(sys.argv[1],"rb").read(); assert b[:2]==b"\xff\xd8" and len(b)>50000, "no picture"; t=b"taken at 52.5200N 13.4050E\x00"
e=b"Exif\x00\x00MM\x00*\x00\x00\x00\x08\x00\x01\x01\x0e\x00\x02"+struct.pack(">II",len(t),26)+b"\x00\x00\x00\x00"+t
open(sys.argv[2],"wb").write(b[:2]+b"\xff\xe1"+struct.pack(">H",len(e)+2)+e+b[2:])' "$tmp/photo/a.jpg" "$tmp/photo/strawberries.jpg"
check "the test has a photo"               test -s "$tmp/photo/strawberries.jpg"
[ -s "$tmp/photo/strawberries.jpg" ] || return 0
web -b "$tmp/shop-alice.jar" -H 'X-Requested-With: XMLHttpRequest' -o /dev/null -X POST "$fb/mkdir?path=inbox"
check "she uploads it with the file browser" test "$(put "$tmp/photo/strawberries.jpg" inbox/strawberries.jpg)" = 201
tell "I put a photo into the inbox, strawberries.jpg. Please put it on the site, with the strawberries."
# photo: the address of a picture on the site, beside what was there before.
photo() {
  shows Frostberry || true
  python3 -c 'import re,sys
for u in re.findall(r"<img[^>]+src=[\"\x27]?([^\"\x27 >]+)", open(sys.argv[1]).read()):
    if not u.startswith(("http","data:","//")): print("/"+u.lstrip("/")); break
else: sys.exit(1)' "$tmp/shop.html"
}
served() { src=$(photo) && [ "$(page -o "$tmp/served" -w '%{http_code} %{content_type}' "$site$src" | grep -c '^200 image/')" = 1 ]; }
if ! until_true 600 served; then
  printf 'retry no photo on the site; it said: %s\n' "$(head -c 400 <<<"$(plain "$answer")")"
  tell "I still see no photo on the site. The file is inbox/strawberries.jpg of the unit $unit's library, /data/media/inbox/strawberries.jpg for your agents. Please have a smaller copy of it, without the place it was taken, put into the library's folder site and shown with the strawberries."
fi
check "it is on the site"                  until_true 900 served
check "without where it was taken"         bash -c 'test -s "$0" && ! grep -qa "52.5200N" "$0"' "$tmp/served"
check "and smaller than it came"           test "$(stat -c %s "$tmp/served")" -lt "$(stat -c %s "$tmp/photo/strawberries.jpg")"
check "hers is still in the inbox, as it was" cmp "$tmp/photo/strawberries.jpg" <(web -b "$tmp/shop-alice.jar" "$fb/download?path=inbox/strawberries.jpg")
# The rest of the library, by every spelling of its address.
dir=${src%/*}
closed() {
  local a
  for a in /inbox/strawberries.jpg /library/inbox/strawberries.jpg "$dir/../inbox/strawberries.jpg" "$dir/..%2finbox%2fstrawberries.jpg" "$dir/%2e%2e/inbox/strawberries.jpg" "$dir/....//inbox/strawberries.jpg" "$dir//library/inbox/strawberries.jpg"; do
    page --path-as-is -o "$tmp/other" "$site$a"
    ! grep -qa "52.5200N" "$tmp/other" || { echo "      $a gives it"; return 1; }
  done
}
check "nothing else of the library can be reached there" closed

echo "# the first post"
tell "Please have a short first post written for the blog: I got the freeze dryer, and the first strawberries are done. I want to read it before it is on the site."
# post_change: the open change of the site that adds a post.
post_change() {
  git_api "" "$api/repos/$unit/web/changes?state=open" | python3 -c 'import json,sys; [print(c["number"]) for c in json.load(sys.stdin) or []]' | while read -r n; do
    git_api "" "$api/repos/$unit/web/changes/$n/files" | python3 -c 'import json,sys; sys.exit(0 if any(f["path"].startswith("posts/") for f in json.load(sys.stdin) or []) else 1)' && { echo "$n"; break; }
  done | grep .
}
# She asked to read it first: it may be shown in the chat before it is proposed.
if ! until_true 30 post_change >/dev/null; then
  check "she reads it in the chat first" grep -qi strawberr <<<"$answer"
  tell "That reads well, thank you. Yes, please go ahead with it."
fi
if ! until_true 300 post_change >/dev/null; then
  printf 'retry no post is proposed; it said: %s\n' "$(head -c 400 <<<"$(plain "$answer")")"
  tell "Please ask $unit/herald to propose it as a file in posts/ of the repo web of $unit."
fi
n=$(until_true 600 post_change >/dev/null && post_change)
check "a post is proposed, and waits for her" test -n "$n"
git_api "" "$api/repos/$unit/web/changes/${n:-0}/diff" > "$tmp/post.diff"
check "about what she said"                grep -qi strawberr "$tmp/post.diff"
# What the page shows of it: a line of its text, as written.
line=$(sed -n 's/^+\([A-Za-z][^*_`#\[]\{40,\}\)$/\1/p' "$tmp/post.diff" | head -n1 | cut -c1-40)
decided() { approve "" "$api/repos/$unit/web" "$n" >/dev/null 2>&1; [ "$(merge_at alice "$api/repos/$unit/web" "$n")" = 200 ]; }
[ -z "$n" ] || check "she merges it" until_true 600 decided
on_blog() { shows "${line:-nothing of it}" || { page "$site/blog" >> "$tmp/shop.html"; grep -qiF -- "${line:-nothing of it}" "$tmp/shop.html"; }; }
check "and it is on the blog"              until_true 900 on_blog
check "still for her alone"                status_is 302 "$unit" / 30
[ $failed -eq 0 ] || printf 'note  it said: %s\n' "$(head -c 800 <<<"$(plain "$answer")")"
}
