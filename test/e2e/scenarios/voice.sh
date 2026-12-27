# shellcheck shell=bash
# voice: talking with the commander (docs/status.md, Chats in the app). The
# API reads answers aloud with the installation's text-to-speech service
# (TTS_URL) and writes down what people say with its speech-to-text service
# (STT_URL, a Whisper ASR web service), both outside Garrison like ComfyUI.
# bob says his question into the app's microphone (a recording Kokoro made,
# played into Chromium as its microphone), the commander answers, and the
# answer is read aloud (test/ui/voice.py). Needs both real services (from
# .env, see test/vm/steps.sh), else skipped. From the fixture team.
section_voice() {
echo "# voice: bob talks with the commander"
if [ -z "${TTS_URL:-}" ] || [ -z "${STT_URL:-}" ]; then
  echo "skip: needs a text-to-speech and a speech-to-text service (TTS_URL and STT_URL in .env)"
  return 0
fi
[ -s "$ETC/llm-api-key" ] || { echo "skip  no LLM key in $ETC/llm-api-key"; return 0; }
local tts stt wav
tts=$(vm_url "$TTS_URL")
stt=$(vm_url "$STT_URL")
check "a text-to-speech service answers"   bash -c 'curl -sf --max-time 10 "$0/v1/voices" | grep -q voices' "$tts"
check "a speech-to-text service answers"   bash -c 'curl -sf --max-time 10 "$0/health" | grep -q loaded' "$stt"
code=$(api_send bob GET /v1/me)
check "without them the app offers no voice" grep -q '"speech":false,"transcribe":false' "$tmp/api-bob.json"

sed -i '/^TTS_URL=/d; /^STT_URL=/d' $ETC/install.env
{ echo "TTS_URL=$tts"; echo "STT_URL=$stt"; } >> $ETC/install.env
kubectl --namespace garrison rollout restart deployment/api >/dev/null && kubectl --namespace garrison rollout status deployment/api --timeout 300s >/dev/null 2>&1
voice_on() { api_send bob GET /v1/me >/dev/null && grep -q '"speech":true,"transcribe":true' "$tmp/api-bob.json"; }
check "with them the API offers both"      until_true 120 voice_on

echo "# through the API, as the app calls it"
# speak_mp3: the API speaks an answer as the app sends it. The text-to-speech
# service may share its GPU with ComfyUI, which animalfacts keeps busy: the
# first call once took longer than curl's 20 seconds, so it may take 60.
speak_mp3() {
  [ "$(api_as bob /v1/speech -m 60 -o "$tmp/voice.mp3" -w '%{http_code}' -X POST -H "Origin: https://app.garrison.$DOMAIN" \
    -H 'Content-Type: application/json' --data-binary '{"text":"## Done\n\nThe **todo** app runs. See [its page](https://todo.example)."}')" = 200 ] &&
    [ "$(stat -c %s "$tmp/voice.mp3")" -gt 2000 ]
}
check "an answer is read aloud, as MP3"    until_true 150 speak_mp3
# What bob says, as Kokoro speaks it: a WAV Chromium plays as its microphone.
wav=test/ui/voice-ask.wav
curl -sf --max-time 120 -H 'Content-Type: application/json' -o "$wav" "$tts/v1/audio/speech" \
  --data-binary '{"model":"kokoro","input":"Which apps run in my units, and are they up?","voice":"am_adam","response_format":"wav"}'
check "a recording of bob's question"      bash -c "head -c 4 $wav | grep -q RIFF"
code=$(api_as bob /v1/transcribe -o "$tmp/api-bob.json" -w '%{http_code}' -X POST -H "Origin: https://app.garrison.$DOMAIN" \
  -H 'Content-Type: audio/wav' --data-binary "@$wav")
check "what it says is written down"       bash -c "[ $code = 200 ] && grep -qi 'apps' $tmp/api-bob.json"
[ $failed -eq 0 ] || printf 'note  it wrote: %s\n' "$(head -c 300 "$tmp/api-bob.json")"
check "someone else's page may not send it" test "$(api_as bob /v1/transcribe -o /dev/null -w '%{http_code}' -X POST \
  -H "Origin: https://todo.$DOMAIN" -H 'Content-Type: audio/wav' --data-binary "@$wav")" = 403

ui_run voice
}
