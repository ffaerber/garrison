# shellcheck shell=bash
# cve: the images that run are looked through for known vulnerabilities
# (control-plane/internal/gitops/scan.go). An image years old runs in todo;
# after a scan todo's people are told of it, each running image has its
# counts, and nothing of the scanner is left. No LLM.

cve_scan() { cat /var/lib/garrison/deployer/scan.json 2>/dev/null; }
# cve_is EXPR: EXPR, Python on the last scan d, holds.
cve_is() { [ "$(cve_scan | jval "$1")" = True ]; }

section_cve() {
  local key
  key=$(python3 -c 'import hashlib,hmac,sys; print(hmac.new(open(sys.argv[1]).read().strip().encode(), b"garrison agent service v1", hashlib.sha256).hexdigest())' "$ETC/admin-password")
  scan_now() { [ "$(sys_curl -s -o /dev/null -w '%{http_code}' -X POST -H "X-Garrison-Service: $1" http://deployer:8090/scan)" = "$2" ]; }
  check "the daily scan is off in a test's VM"  grep -qx 'SCAN_IMAGES=off' "$ETC/install.env"

  echo "# an image years old runs in todo"
  kubectl --namespace app-todo-todo run old-web --image=nginx:1.21.0 --labels=garrison.unit=todo,garrison.io/stack=oldweb >/dev/null
  check "it runs"                               kubectl --namespace app-todo-todo wait pod/old-web --for=condition=Ready --timeout=180s
  check "a scan needs the platform's key"       scan_now wrong 403
  check "a scan starts"                         scan_now "$key" 202
  check "and one at a time"                     scan_now "$key" 409
  check "every image is looked through"         until_true 3600 cve_is 'bool(d.get("at"))'
  echo "      $(cve_scan | jval '"%d images, %d high or critical with a fix, %d urgent, %d not scanned" % (len(d["images"]), sum(i["fixed"] for i in d["images"]), sum(len(i.get("urgent") or []) for i in d["images"]), sum(1 for i in d["images"] if i.get("error")))')"
  cve_scan | jval '"\n".join("      not scanned: %s: %s" % (i["image"], i["error"]) for i in d["images"] if i.get("error"))'
  check "none was left out"                     cve_is 'not any(i.get("error") for i in d["images"])'
  check "Grafana is among them"                 cve_is 'any("grafana/grafana" in i["image"] and i["counts"] for i in d["images"])'
  check "and todo's own app, from the private registry" cve_is 'any("/todo/" in i["image"] and not i.get("error") for i in d["images"])'
  check "the old image has urgent ones"         cve_is 'any("nginx:1.21.0" in i["image"] and i["urgent"] for i in d["images"])'
  check "todo's people are told"                until_true 60 in_feed alice ns=todo "e['kind'] == 'vulnerability' and 'oldweb' in e['title']"
  check "nothing of garrison's reaches bob"     bash -c '! grep -q "\"kind\":\"vulnerability\",[^}]*\"unit\":\"garrison\"" <<<"$0"' "$(feed bob '/api/events?limit=500')"
  check "no scanner is left running"            bash -c '[ -z "$(kubectl --namespace garrison get jobs --output name | grep image-scan)" ]'
  kubectl --namespace app-todo-todo delete pod old-web --wait=false >/dev/null
}
