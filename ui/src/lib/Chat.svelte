<script>
  // One chat with an agent: its messages, the agent's answer as it comes
  // (its steps, then its text), and a box to say something. A chat not
  // started yet (id 0) starts with the first message, with agent. A turn
  // runs on in the agent service when the page closes: opened again, the
  // chat follows it from its start.
  //
  // Where the installation has speech services, the person can talk: the
  // microphone button records until they pause (or press it again), and
  // what they said is sent, or added to what they typed. Read aloud speaks
  // each new answer; Play on an answer speaks it again.
  //
  // Pictures go with a message: chosen or taken with the phone's camera,
  // pasted, or dropped on the chat.
  import { onDestroy, tick, untrack } from 'svelte';
  import { base, get, post, stream } from './api.js';
  import { markdown, turnState, applyTurn, one, whoDecides, news } from './chat.js';
  import { MOST, shrink, picturesIn } from './pictures.js';
  import { voice, record, transcribe, speak, silence } from './voice.js';

  let { agent, id = 0, started = () => {}, placeholder = 'Ask…' } = $props();
  let chatId = $state(id);
  let messages = $state([]);
  let live = $state(null); // the turn running: turnState()
  // next: the steps the agent offered after its last answer, as buttons.
  let next = $state([]);
  let error = $state('');
  let text = $state('');
  let pictures = $state([]); // to send with it: JPEGs in base64
  let shrinking = $state(false);
  let picker;
  let box;
  let list;

  // Voice: what the API offers, the recording running ('listening', then
  // 'writing' while it is written down), and whether answers are read
  // aloud (remembered in the browser).
  let offers = $state({ speech: false, transcribe: false });
  voice().then((v) => (offers = v));
  let hearing = $state(''); // '', 'listening', 'writing'
  let recording = null;
  let saying = $state(0); // the message read aloud now, by id
  let aloud = $state(false);
  // Who decides on what the agent changes in its unit, for the empty
  // chat: the unit's setting; unknown for the platform's agents, which
  // work across units, and for a unit that cannot be read.
  const unitOf = agent.split('/')[0];
  let decide = $state('');
  $effect(() => {
    if (unitOf && unitOf !== 'garrison') get(`/v1/units/${unitOf}`).then((u) => (decide = u.decide || '')).catch(() => {});
  });
  try { aloud = localStorage.getItem('garrison.aloud') === 'on'; } catch { /* no storage */ }
  function toggleAloud() {
    aloud = !aloud;
    try { localStorage.setItem('garrison.aloud', aloud ? 'on' : 'off'); } catch { /* no storage */ }
    if (!aloud) { silence(); saying = 0; }
  }
  onDestroy(() => { recording?.cancel(); silence(); });

  async function play(m) {
    if (saying === m.id) { silence(); saying = 0; return; }
    saying = m.id;
    try { await speak(m.text); } catch (e) { if (e.message) error = e.message; }
    if (saying === m.id) saying = 0;
  }

  async function listen() {
    if (hearing === 'listening') return heard();
    if (hearing) return;
    silence(); saying = 0;
    error = '';
    try {
      recording = await record({ onQuiet: heard });
      hearing = 'listening';
    } catch (e) {
      error = e.name === 'NotAllowedError' ? 'The browser may not use the microphone: allow it for this page.' : 'No microphone: ' + e.message;
    }
  }

  // heard ends the recording and sends what was said, or adds it to what
  // is typed.
  async function heard() {
    if (hearing !== 'listening' || !recording) return;
    hearing = 'writing';
    const r = recording;
    recording = null;
    try {
      const said = (await transcribe(await r.stop())).trim();
      if (!said) { error = 'Nothing was heard. Try again, a little closer to the microphone.'; return; }
      if (text.trim() || live) { text = (text.trim() + ' ' + said).trim(); box?.focus(); }
      else { text = said; send(); }
    } catch (e) {
      error = e.message;
    } finally {
      hearing = '';
    }
  }

  // attach adds files to the message, made smaller first.
  async function attach(files) {
    if (!files.length) return;
    error = '';
    shrinking = true;
    try {
      for (const f of files) {
        if (pictures.length >= MOST) { error = `At most ${MOST} pictures in one message.`; break; }
        pictures = [...pictures, await shrink(f)];
      }
    } catch (e) { error = e.message; }
    shrinking = false;
    box?.focus();
  }
  function chosen(ev) {
    attach([...ev.target.files]);
    ev.target.value = ''; // the same one may be chosen again
  }
  function pasted(ev) {
    const files = picturesIn(ev.clipboardData);
    if (files.length) { ev.preventDefault(); attach(files); }
  }
  function dropped(ev) {
    const files = picturesIn(ev.dataTransfer);
    if (files.length) { ev.preventDefault(); attach(files); }
  }

  // lastStep is what the agent does now: its latest step's first line.
  let lastStep = $derived(live ? (live.steps.trim().split('\n').pop() || '').slice(0, 160) : '');

  async function scroll() {
    await tick();
    if (list) list.scrollTop = list.scrollHeight;
  }

  // read reads the chat from the API. Before the person's eyes, what the
  // agent wrote counts as read; in a page behind others it does not, so
  // their phone tells them of it (docs/notifications.md).
  const read = () => get(`/v1/chats/${chatId}${document.hidden ? '?peek=1' : ''}`);

  // load reads the chat; one working is followed, unless again is false:
  // after a follow that found no turn, which would ask once more and again.
  async function load(again = true) {
    if (!chatId) return;
    try {
      const c = await read();
      messages = c.messages;
      scroll();
      if (c.chat.working && !live && again) follow();
    } catch (e) {
      error = e.message;
    }
  }
  // Once: another chat is another Chat ({#key} where it is used).
  $effect(() => untrack(load));

  // look reads the chat again while nothing runs here: an agent says things
  // no message waits for (a late answer, and its turn with it), which an
  // open page would show only when loaded again.
  async function look() {
    if (!chatId || live || document.hidden) return;
    try {
      const c = await get(`/v1/chats/${chatId}`);
      if (live) return; // sent meanwhile
      if (news(messages, c.messages)) { messages = c.messages; scroll(); }
      if (c.chat.working) follow();
    } catch { /* the next look, or what the person does, says it */ }
  }
  const looking = setInterval(look, 10000);
  // Back before the person: read, and new at once.
  const back = () => look();
  document.addEventListener('visibilitychange', back);
  onDestroy(() => { clearInterval(looking); document.removeEventListener('visibilitychange', back); });

  // run reads a turn's stream into live, then the stored messages.
  async function run(method, path, body) {
    live = turnState();
    scroll();
    let answer = ''; // a new answer, to read aloud
    let had = false; // there was a turn to read
    try {
      had = await stream(method, path, body, (kind, data) => {
        live = applyTurn(live, kind, data);
        scroll();
      });
      if (had && live && !live.done) {
        // The stream broke off; the turn goes on: follow it again.
        live = null;
        return recover();
      }
      if (live?.error) error = live.error;
      next = live?.next || [];
      answer = live?.done && !live.error ? live.text : '';
    } catch (e) {
      // Busy with another turn (another tab's): this message was not
      // taken. Follow that turn; the caller keeps the message.
      if (e.status === 409) { live = null; await follow(); return 'busy'; }
      // Not reached (a network that changed, a proxy that dropped a long
      // stream): the turn may run on in the agent service; find it again.
      if (!e.status) { live = null; return recover(); }
      error = e.message;
    }
    live = null;
    await load(method !== 'GET' || had);
    if (aloud && offers.speech && answer.trim()) {
      const last = messages.findLast((m) => m.role !== 'person');
      if (last) play(last);
    }
  }

  // recover reads the chat again after the connection was lost, a few
  // times with a pause, and follows its turn if one still runs; only then
  // does it say Garrison cannot be reached.
  async function recover() {
    for (let i = 1; i <= 5; i++) {
      await new Promise((ok) => setTimeout(ok, 1500 * i));
      try {
        const c = await read();
        messages = c.messages;
        error = '';
        scroll();
        if (c.chat.working) return follow();
        return;
      } catch (e) {
        if (e.status) { error = e.message; return; }
      }
    }
    error = 'Garrison cannot be reached, or your sign-in lapsed. Reload the page.';
  }

  function follow() {
    return run('GET', `/v1/chats/${chatId}/turn`);
  }

  // send sends what is in the box: one at a time (one), from the first
  // Enter until its turn ends; the form is never sent by the browser.
  function send(ev) {
    ev?.preventDefault();
    return sendOnce();
  }
  const sendOnce = one(async () => {
    const said = text.trim();
    const shown = pictures;
    if ((!said && !shown.length) || live || shrinking) return;
    error = '';
    if (!chatId) {
      try {
        const c = await post('/v1/chats', { agent });
        chatId = c.id;
        started(c.id);
      } catch (e) {
        error = e.message;
        return;
      }
    }
    text = '';
    pictures = [];
    next = [];
    messages = [...messages, { id: -Date.now(), role: 'person', text: said, pictures: shown.map((data) => ({ id: '', data })) }];
    if (await run('POST', `/v1/chats/${chatId}/messages`, shown.length ? { text: said, pictures: shown } : { text: said }) === 'busy') {
      // Not sent: back in the box, unless something new was typed meanwhile.
      if (!text.trim()) text = said;
      if (!pictures.length) pictures = shown;
      error = 'The agent was still answering another message here, so yours was not sent. It is back in the box: send it again when this answer is done.';
    }
    box?.focus();
  });

  function keys(ev) {
    if (ev.key === 'Enter' && !ev.shiftKey && !ev.isComposing) send(ev);
  }
</script>

<div class="chat" data-testid="chat" role="group" ondragover={(ev) => ev.preventDefault()} ondrop={dropped}>
  <div class="msgs" bind:this={list}>
    {#each messages as m (m.id)}
      {#if m.role === 'person'}
        <div class="msg me" data-testid="said">{#if m.pictures?.length}<span class="pics">{#each m.pictures as p, i (i)}<img
              src={p.data ? `data:image/jpeg;base64,${p.data}` : `${base}/v1/chats/${chatId}/pictures/${p.id}`} alt={p.says || 'a picture you sent'} title={p.says || ''} />{/each}</span>{/if}{m.text}</div>
      {:else}
        <div class="msg agent" data-testid="answer">
          {#if m.steps}<details class="steps"><summary>Steps</summary><pre>{m.steps}</pre></details>{/if}
          <div class="text">{@html markdown(m.text)}</div>
          {#if offers.speech && m.text}
            <button type="button" class="ghost play" class:on={saying === m.id} onclick={() => play(m)} data-testid="play"
              aria-label={saying === m.id ? 'Stop reading aloud' : 'Read aloud'}>{saying === m.id ? '■ Stop' : '▶ Play'}</button>
          {/if}
        </div>
      {/if}
    {/each}
    {#if live}
      <div class="msg agent working" data-testid="working">
        {#if live.steps}
          <details class="steps"><summary>{lastStep || 'Steps'}</summary><pre>{live.steps}</pre></details>
        {/if}
        {#if live.text}<div class="text">{@html markdown(live.text)}</div>{:else}<p class="dots">Working<span>…</span></p>{/if}
      </div>
    {/if}
    {#if next.length && !live}
      <div class="next" data-testid="next">
        {#each next as step}<button type="button" onclick={() => { text = step; send(); }}>{step}</button>{/each}
      </div>
    {/if}
    {#if !messages.length && !live}<p class="muted empty" data-testid="who-decides">Private: only you see this chat. {whoDecides(unitOf, decide)}</p>{/if}
  </div>
  {#if error}<p class="error" data-testid="chat-error">{error}</p>{/if}
  {#if hearing}<p class="muted hearing" data-testid="hearing">{hearing === 'listening' ? 'Listening… it sends when you pause, or press ■.' : 'Writing down what you said…'}</p>{/if}
  {#if pictures.length || shrinking}
    <div class="pics tosend" data-testid="to-send">
      {#each pictures as p, i (i)}
        <button type="button" onclick={() => (pictures = pictures.filter((_, n) => n !== i))} aria-label="Leave this picture out" title="Leave this picture out">
          <img src="data:image/jpeg;base64,{p}" alt="to send" /></button>
      {/each}
      {#if shrinking}<span class="muted">Making it smaller…</span>{/if}
    </div>
  {/if}
  <form onsubmit={send}>
    <textarea bind:this={box} bind:value={text} onkeydown={keys} onpaste={pasted} rows="2" {placeholder} aria-label="Message" data-testid="chat-input"></textarea>
    <div class="actions">
      <input bind:this={picker} type="file" accept="image/*" multiple hidden onchange={chosen} data-testid="pictures" />
      <button type="button" class="mic" onclick={() => picker.click()} aria-label="Send a picture" title="Send a picture">
        <svg viewBox="0 0 24 24" width="18" height="18" aria-hidden="true"><path fill="currentColor" d="M9 4 7.2 6H4a2 2 0 0 0-2 2v10a2 2 0 0 0 2 2h16a2 2 0 0 0 2-2V8a2 2 0 0 0-2-2h-3.2L15 4H9Zm3 4.5a4.5 4.5 0 1 1 0 9 4.5 4.5 0 0 1 0-9Zm0 2a2.5 2.5 0 1 0 0 5 2.5 2.5 0 0 0 0-5Z"/></svg>
      </button>
      {#if offers.transcribe}
        <button type="button" class="mic" class:on={hearing === 'listening'} onclick={listen} disabled={hearing === 'writing'}
          aria-label={hearing === 'listening' ? 'Stop and send' : 'Talk'} title={hearing === 'listening' ? 'Stop and send' : 'Talk'} data-testid="talk">
          {#if hearing === 'listening'}■{:else}<svg viewBox="0 0 24 24" width="18" height="18" aria-hidden="true"><path fill="currentColor" d="M12 15a3 3 0 0 0 3-3V6a3 3 0 0 0-6 0v6a3 3 0 0 0 3 3Zm5-3a5 5 0 0 1-10 0H5a7 7 0 0 0 6 6.92V21h2v-2.08A7 7 0 0 0 19 12h-2Z"/></svg>{/if}
        </button>
      {/if}
      <button type="submit" disabled={(!text.trim() && !pictures.length) || shrinking || !!live}>Send</button>
    </div>
  </form>
  {#if offers.speech}
    <label class="aloud muted"><input type="checkbox" checked={aloud} onchange={toggleAloud} data-testid="aloud" /> Read answers aloud</label>
  {/if}
</div>
