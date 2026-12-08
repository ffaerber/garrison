<script>
  // One chat with an agent: its messages, the agent's answer as it comes
  // (its steps, then its text), and a box to say something. A chat not
  // started yet (id 0) starts with the first message, with agent. A turn
  // runs on in the agent service when the page closes: opened again, the
  // chat follows it from its start.
  import { tick, untrack } from 'svelte';
  import { get, post, stream } from './api.js';
  import { markdown, turnState, applyTurn } from './chat.js';

  let { agent, id = 0, started = () => {}, placeholder = 'Ask…' } = $props();
  let chatId = $state(id);
  let messages = $state([]);
  let live = $state(null); // the turn running: turnState()
  // next: the steps the agent offered after its last answer, as buttons.
  let next = $state([]);
  let error = $state('');
  let text = $state('');
  let box;
  let list;

  // lastStep is what the agent does now: its latest step's first line.
  let lastStep = $derived(live ? (live.steps.trim().split('\n').pop() || '').slice(0, 160) : '');

  async function scroll() {
    await tick();
    if (list) list.scrollTop = list.scrollHeight;
  }

  async function load() {
    if (!chatId) return;
    try {
      const c = await get(`/v1/chats/${chatId}`);
      messages = c.messages;
      scroll();
      if (c.chat.working && !live) follow();
    } catch (e) {
      error = e.message;
    }
  }
  // Once: another chat is another Chat ({#key} where it is used).
  $effect(() => untrack(load));

  // run reads a turn's stream into live, then the stored messages.
  async function run(method, path, body) {
    live = turnState();
    scroll();
    try {
      const had = await stream(method, path, body, (kind, data) => {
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
    } catch (e) {
      if (e.status === 409) { live = null; return follow(); }
      // Not reached (a network that changed, a proxy that dropped a long
      // stream): the turn may run on in the agent service; find it again.
      if (!e.status) { live = null; return recover(); }
      error = e.message;
    }
    live = null;
    await load();
  }

  // recover reads the chat again after the connection was lost, a few
  // times with a pause, and follows its turn if one still runs; only then
  // does it say Garrison cannot be reached.
  async function recover() {
    for (let i = 1; i <= 5; i++) {
      await new Promise((ok) => setTimeout(ok, 1500 * i));
      try {
        const c = await get(`/v1/chats/${chatId}`);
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

  async function send(ev) {
    ev?.preventDefault();
    const said = text.trim();
    if (!said || live) return;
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
    next = [];
    messages = [...messages, { id: -Date.now(), role: 'person', text: said }];
    await run('POST', `/v1/chats/${chatId}/messages`, { text: said });
    box?.focus();
  }

  function keys(ev) {
    if (ev.key === 'Enter' && !ev.shiftKey && !ev.isComposing) send(ev);
  }
</script>

<div class="chat" data-testid="chat">
  <div class="msgs" bind:this={list}>
    {#each messages as m (m.id)}
      {#if m.role === 'person'}
        <div class="msg me" data-testid="said">{m.text}</div>
      {:else}
        <div class="msg agent" data-testid="answer">
          {#if m.steps}<details class="steps"><summary>Steps</summary><pre>{m.steps}</pre></details>{/if}
          <div class="text">{@html markdown(m.text)}</div>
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
    {#if !messages.length && !live}<p class="muted empty">Private: only you see this chat. What the agent changes shows to others as a change to approve.</p>{/if}
  </div>
  {#if error}<p class="error" data-testid="chat-error">{error}</p>{/if}
  <form onsubmit={send}>
    <textarea bind:this={box} bind:value={text} onkeydown={keys} rows="2" {placeholder} aria-label="Message" data-testid="chat-input"></textarea>
    <button type="submit" disabled={!text.trim() || !!live}>Send</button>
  </form>
</div>
