# shellcheck shell=bash
# notify: alice's phone tells her what is new while Garrison is closed
# (docs/notifications.md). In the browser (test/ui/notify.py) she turns it
# on; then a change of bob's waits for her, and the commander answers after
# she has left. The browser makers' push services take nothing from a test,
# so one of its own stands in (test/e2e/pushservice.py); the browser opens
# what it got as a real one would, which shows that the encryption holds.
section_notify() {
local ip port=11600 pid
ip=$(hostname -I | awk '{print $1}')
echo "# a push service"
python3 test/e2e/pushservice.py $port > "$tmp/pushservice.log" 2>&1 &
pid=$!
push_up() { web --max-time 5 "http://$ip:$port/x" | grep -qF '[]'; }
check "it answers"                         until_true 30 push_up
subscribe() { api_send alice POST /v1/push "$(python3 -c 'import json,sys; print(json.dumps({"endpoint": sys.argv[1], "kinds": ["waits"], "name": "x",
  "p256dh": "BCVxsr7N_eNgVRqvHtD0zTZsEc6-VV-JvLexhqUzORcxaOzi6-AYWXvTBHm4bjyPjs7Vd8pZGH6SRpkNtoIAiw4", "auth": "BTBZMqHH6r4Tts7J_aSIgg"}))' "$1")"; }
check "an address that is no push service is refused" test "$(subscribe "http://$ip:$port/alice")" = 400
sed -i '/^PUSH_SERVICES=/d' $ETC/install.env
echo "PUSH_SERVICES=http://$ip:$port" >> $ETC/install.env
kubectl --namespace garrison rollout restart deployment/api >/dev/null && kubectl --namespace garrison rollout status deployment/api --timeout 300s >/dev/null 2>&1
taken() { [ "$(subscribe "http://$ip:$port/spare")" = 201 ]; }
check "the test's own is taken, once it is named" until_true 120 taken
check "and removed again"                  test "$(api_send alice DELETE "/v1/push/$(api_answer alice id)")" = 200

printf 'admins: [alice]\nmembers: [bob]\n' > "$tmp/members.yaml"
check "bob is a member of todo"            set_config todo members.yaml "$tmp/members.yaml"
bob_in() { api_as bob /v1/me | python3 -c 'import json,sys; sys.exit(0 if "todo" in json.load(sys.stdin)["units"] else 1)'; }
check "the Git server knows"               until_true 120 bob_in

UI_SITE="http://$ip:$port" ui_run notify

echo "# what is kept and logged"
check "no device is left"                  test "$(api_as alice /v1/push | jval 'len(d["devices"])')" = 0
check "the service refused nothing"        bash -c "grep -q taken '$tmp/pushservice.log' && ! grep -q refused '$tmp/pushservice.log'"
check "the log names no device's address"  bash -c '! grep -q "11600/" <<<"$0"' "$(logs_since 1h api)"
kill $pid 2>/dev/null
sed -i '/^PUSH_SERVICES=/d' $ETC/install.env
}
