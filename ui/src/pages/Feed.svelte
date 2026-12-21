<script>
  // The feed: what happened in Garrison that the person may see, newest
  // first, with new events on top as they are recorded (the API's live
  // feed, with the same filter); older ones page by page.
  import { onMount } from 'svelte';
  import { get, follow } from '../lib/api.js';
  import { views, query, merge, latest } from '../lib/garrison.js';
  import Entry from '../lib/Entry.svelte';

  let { me, inbox } = $props();
  const params = new URLSearchParams(location.search);
  let filter = $state({ ns: params.get('ns') || '', view: params.get('view') || '', q: params.get('q') || '' });
  let events = $state([]);
  let fresh = $state(new Set());
  let loading = $state(true);
  let more = $state(false);
  let error = $state('');
  let now = $state(Date.now());
  let units = $derived([...new Set([...(me?.units || []), ...events.map((e) => e.unit).filter(Boolean)])].sort());
  let waiting = $derived(inbox ? inbox.questions.length + inbox.changes.length + inbox.broken.length : 0);
  const page = 100;
  let stop = () => {};

  // loads: only the newest load's answer is shown, and only it follows
  // the stream; one that comes back after a newer began is dropped.
  const loads = latest();
  async function load() {
    stop();
    stop = () => {};
    const mine = loads.start();
    loading = true;
    error = '';
    const q = query(filter);
    history.replaceState({}, '', q ? `/?${q}` : '/');
    let got = [];
    try {
      got = await get(`/v1/events?limit=${page}&${q}`);
    } catch (e) {
      if (!loads.current(mine)) return;
      error = e.message;
    }
    if (!loads.current(mine)) return;
    events = got;
    more = events.length === page;
    loading = false;
    // Live from the newest shown: nothing between is missed.
    stop = follow(q, events[0]?.id || 0, {
      onEvent: (e) => {
        events = merge(events, [e]);
        fresh = new Set([...fresh, e.id]);
      },
      onReset: load,
    });
  }

  async function older() {
    const mine = loads.now();
    const last = events[events.length - 1];
    const es = await get(`/v1/events?limit=${page}&before=${last.id}&${query(filter)}`);
    if (!loads.current(mine)) return;
    events = [...events, ...es];
    more = es.length === page;
  }

  let typing;
  function search() {
    clearTimeout(typing);
    typing = setTimeout(load, 300);
  }

  onMount(() => {
    load();
    const tick = setInterval(() => (now = Date.now()), 30000);
    return () => { loads.end(); stop(); clearInterval(tick); clearTimeout(typing); };
  });
</script>

{#if waiting}
  <a class="waiting-note panel" href="/inbox">{waiting} thing{waiting === 1 ? '' : 's'} waiting for you</a>
{/if}

<div class="filters">
  <div class="tabs">
    {#each views as [name, label]}
      <button class:on={filter.view === name} onclick={() => { filter.view = name; load(); }}>{label}</button>
    {/each}
  </div>
  <select bind:value={filter.ns} onchange={load} aria-label="Unit">
    <option value="">All units</option>
    {#each units as u}<option value={u}>{u}</option>{/each}
  </select>
  <input type="search" placeholder="Search titles, people, agents, repos" bind:value={filter.q} oninput={search} aria-label="Search" />
</div>

{#if error}
  <p class="error">{error}</p>
{:else if loading && !events.length}
  <p class="empty">Loading…</p>
{:else if !events.length}
  <div class="panel"><p class="empty">Nothing here yet.</p></div>
{:else}
  <ol class="feed panel" data-testid="feed">
    {#each events as e (e.id)}<Entry {e} {now} fresh={fresh.has(e.id)} />{/each}
  </ol>
  {#if more}<button class="more" onclick={older}>Older</button>{/if}
{/if}
