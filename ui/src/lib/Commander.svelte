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
  $effect(() => {
    if (open && !loaded) {
      loaded = true;
      list().then(() => { if (chats.length) shown = chats[0].id; });
    }
  });

  // fresh counts the New chats asked for: part of the Chat's key, so New
  // right after a new chat began (shown still 0) starts another one.
  let fresh = $state(0);
  function pick(ev) {
    shown = +ev.target.value;
    if (!shown) fresh++;
  }
</script>

{#if open}
  <aside class="side" aria-label="Commander" data-testid="commander">
    <div class="side-head">
      <b>Commander</b>
      <select aria-label="Earlier chats" onchange={pick} value={shown}>
        <option value={0}>New chat</option>
        {#each chats as c (c.id)}<option value={c.id}>{c.unread && c.id !== shown ? '• ' : ''}{c.title || 'A chat'}</option>{/each}
      </select>
      <button class="ghost" onclick={() => { shown = 0; fresh++; }} title="Start a new chat">New</button>
      <button class="ghost" onclick={() => (open = false)} aria-label="Close">×</button>
    </div>
    {#key `${shown}:${fresh}`}
      <Chat {agent} id={shown} started={list} placeholder="Ask about anything in Garrison: an app, a link, a change, a new unit…" />
    {/key}
  </aside>
{/if}
