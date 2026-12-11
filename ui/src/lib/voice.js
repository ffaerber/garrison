// Talking with the agents: what the person says, recorded in the browser
// and written down by the installation's speech-to-text service, and the
// agents' answers read aloud by its text-to-speech service, both through
// the API (/v1/transcribe, /v1/speech). The audio stays on the person's
// own services.
import { get, send } from './api.js';
import { quiet } from './chat.js';

let offered;
// voice answers what the API offers ({speech, transcribe}), asked once;
// transcribe only where the browser can record.
export function voice() {
  offered ||= get('/v1/me')
    .then((m) => ({ speech: !!m.speech, transcribe: !!m.transcribe && canRecord() }))
    .catch(() => ({ speech: false, transcribe: false }));
  return offered;
}

export const canRecord = () => !!(globalThis.navigator?.mediaDevices?.getUserMedia && globalThis.MediaRecorder);

// record starts recording the microphone. It stops by itself once the
// person stopped talking (onQuiet), or after max milliseconds; stop()
// stops it and answers the recording, cancel() drops it.
export async function record({ onQuiet = () => {}, max = 120000 } = {}) {
  const stream = await navigator.mediaDevices.getUserMedia({ audio: { echoCancellation: true, noiseSuppression: true } });
  const rec = new MediaRecorder(stream);
  const chunks = [];
  rec.ondataavailable = (e) => e.data.size && chunks.push(e.data);
  rec.start();
  const started = Date.now();

  // The level, a few times a second, for quiet().
  let ctx, timer;
  const levels = [];
  try {
    ctx = new AudioContext();
    const meter = ctx.createAnalyser();
    meter.fftSize = 1024;
    ctx.createMediaStreamSource(stream).connect(meter);
    const buf = new Float32Array(meter.fftSize);
    timer = setInterval(() => {
      meter.getFloatTimeDomainData(buf);
      let sum = 0;
      for (const x of buf) sum += x * x;
      const t = Date.now() - started;
      levels.push([t, Math.sqrt(sum / buf.length)]);
      if (levels.length > 200) levels.shift();
      if (quiet(levels) || t > max) { clearInterval(timer); onQuiet(); }
    }, 100);
  } catch { /* no level: the person stops it */ }

  let done;
  const end = () => {
    clearInterval(timer);
    ctx?.close().catch(() => {});
    stream.getTracks().forEach((t) => t.stop());
  };
  return {
    stop() {
      done ||= new Promise((ok) => {
        rec.onstop = () => { end(); ok(new Blob(chunks, { type: rec.mimeType || 'audio/webm' })); };
        rec.state === 'inactive' ? rec.onstop() : rec.stop();
      });
      return done;
    },
    cancel() { rec.onstop = end; if (rec.state !== 'inactive') rec.stop(); else end(); },
  };
}

// transcribe answers what a recording says, as text.
export async function transcribe(blob) {
  const r = await send('POST', '/v1/transcribe', blob, blob.type || 'application/octet-stream');
  return (await r.json()).text || '';
}

// One answer is read aloud at a time: playing another, or recording,
// stops the one before.
let playing = null;

export function silence() {
  if (!playing) return;
  playing.audio.pause();
  URL.revokeObjectURL(playing.url);
  playing.done();
  playing = null;
}

// speak reads text (an answer's markdown) aloud; it resolves when it ends
// or another took its place.
export async function speak(text) {
  silence();
  const r = await send('POST', '/v1/speech', JSON.stringify({ text }), 'application/json');
  const url = URL.createObjectURL(await r.blob());
  const audio = new Audio(url);
  return new Promise((ok, fail) => {
    const me = { audio, url, done: ok };
    playing = me;
    audio.onended = () => { if (playing === me) { playing = null; URL.revokeObjectURL(url); } ok(); };
    audio.play().catch((e) => { if (playing === me) playing = null; URL.revokeObjectURL(url); fail(e); });
  });
}
