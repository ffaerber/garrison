<script>
  // The commander, beside every page: the person's private chat with
  // Garrison's commander, for anything across Garrison (an app's state, a
  // link, a change in some unit, a new unit). It has the overview, not a
  // unit's context: say which unit something is about. Earlier chats stay
  // to pick from; New starts another.
  import { get } from './api.js';
  import Chat from './Chat.svelte';

  let { open = $bindable(false), agent } = $props();
  let chats = $state([]);
  // shown is the chat on screen (0: a new one); changing it opens another.
  // A new chat that starts keeps its place: only the list learns of it.
  let shown = $state(0);
  let loaded = $state(false);

  async function list() {
    try {
      chats = await get(`/v1/chats?agent=${encodeURIComponent(agent)}`);
    } catch { /* the chat says what fails */ }
  }
  // chosen: the person has begun already (New, an earlier chat, a word in
  // the box) when the list comes: then the latest chat is not opened over
  // it, where their next message would go into another chat than the last.
  let chosen = false;
  $effect(() => {
    if (open && !loaded) {
      loaded = true;
      list().then(() => { if (chats.length && !chosen) shown = chats[0].id; });
    }
  });

  // fresh counts the New chats asked for: part of the Chat's key, so New
  // right after a new chat began (shown still 0) starts another one.
  let fresh = $state(0);
  function pick(id) {
    chosen = true;
    shown = id;
    if (!shown) fresh++;
  }
</script>

{#if open}
  <aside class="side" aria-label="Commander" data-testid="commander" oninput={() => (chosen = true)}>
    <div class="side-head">
      <b>Commander</b>
      <select aria-label="Earlier chats" onchange={(ev) => pick(+ev.target.value)} value={shown}>
        <option value={0}>New chat</option>
        {#each chats as c (c.id)}<option value={c.id}>{c.unread && c.id !== shown ? '• ' : ''}{c.title || 'A chat'}</option>{/each}
      </select>
      <button class="ghost" onclick={() => pick(0)} title="Start a new chat">New</button>
      <button class="ghost" onclick={() => (open = false)} aria-label="Close">×</button>
    </div>
    {#key `${shown}:${fresh}`}
      <Chat {agent} id={shown} started={() => { chosen = true; list(); }} placeholder="Ask about anything in Garrison: an app, a link, a change, a new unit…" />
    {/key}
  </aside>
{/if}
