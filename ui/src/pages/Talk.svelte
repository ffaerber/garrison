<script>
  // Talking to one of a unit's agents: the person's chats with it there,
  // private, and the one open. The agent works in the unit, as the person;
  // what it changes goes to the unit, which decides whether people approve it.
  import { get } from '../lib/api.js';
  import Chat from '../lib/Chat.svelte';

  let { unit, agent } = $props();
  const id = `${unit}/${agent}`;
  let about = $state(null);
  let chats = $state([]);
  let shown = $state(0);
  // active is the chat being had: shown, or the new one it became.
  let active = $state(0);
  // fresh counts the New chats asked for: part of the Chat's key, so New
  // right after a new chat began (shown still 0) starts another one.
  let fresh = $state(0);
  let error = $state('');
  // starts: the person may start a chat with it here. Not with one that
  // serves all of Garrison (the operator): the commander hands it work, and
  // only the chats of that are here.
  let starts = $state(true);
  // chosen: the person has begun already (a chat picked, New, a word in
  // the box) when the list comes: no other chat is opened over it.
  let chosen = false;
  function pick(id) {
    chosen = true;
    shown = active = id;
    if (!id) fresh++;
  }

  async function list() {
    try {
      chats = await get(`/v1/chats?agent=${encodeURIComponent(id)}`);
    } catch (e) {
      error = e.message;
    }
  }
  $effect(() => {
    // Its description: among the unit's agents, or the Garrison-wide ones
    // (a hand-over to the operator lands here too).
    Promise.all([get(`/v1/chats/agents?unit=${unit}`), get('/v1/chats/agents')]).then(([here, wide]) => {
      about = [...here, ...wide].find((a) => a.id === id || a.name === agent) || null;
      starts = [...here, ...wide].some((a) => a.id === id);
    }).catch(() => {});
    // ?chat=N opens that chat: where a hand-over links.
    const asked = +new URLSearchParams(location.search).get('chat') || 0;
    list().then(() => {
      if (chosen) return;
      if (asked && chats.some((c) => c.id === asked)) shown = active = asked;
      else if (chats.length) shown = active = chats[0].id;
    });
  });
</script>

<a class="back" href="/u/{unit}">← {unit}</a>
<h1>{agent} <small class="muted">in {unit}</small></h1>
{#if about?.description}<p class="muted">{about.description}</p>{/if}
{#if error}<p class="error" data-testid="error">{error}</p>{/if}
{#if starts || chats.length}
<div class="talk" oninput={() => (chosen = true)}>
  <nav class="chats" aria-label="Chats">
    {#if starts}<button class:on={active === 0} onclick={() => pick(0)}>+ New chat</button>{/if}
    {#each chats as c (c.id)}
      <button class:on={active === c.id} onclick={() => pick(c.id)} title={c.title}>{#if c.unread && active !== c.id}<span class="dot" title="New from the agent"></span>{/if}{c.title || 'A chat'}{#if c.working} <i class="busy">working</i>{/if}</button>
    {/each}
  </nav>
  {#if starts || shown}
    {#key `${shown}:${fresh}`}
      <Chat agent={id} id={shown} started={(c) => { chosen = true; active = c; list(); }} placeholder="Ask {agent} about {unit}…" />
    {/key}
  {/if}
</div>
{:else}
  <p class="muted" data-testid="by-commander">The {agent} gets its work from the commander. Ask the commander, at the top of the page; what the {agent} does for you in {unit} then shows here.</p>
{/if}
