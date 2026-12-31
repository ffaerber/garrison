<script>
  // The LLM providers and models, for root admins: each provider's key
  // (stored, never shown), a new provider (its key stored, its entry
  // proposed as a change), and the default model and each agent's,
  // proposed as one change to review.
  import { get, put, post, del } from '../lib/api.js';
  let { go } = $props();
  let m = $state(null);
  let error = $state('');
  let notice = $state('');
  let busy = $state(false);
  let keys = $state({});
  let add = $state({ name: '', url: '', key: '', include: '' });
  let choice = $state({ default: '', sees: '', agents: {} });

  async function load() {
    try {
      m = await get('/v1/models');
      choice = { default: m.default, sees: m.sees || '', agents: Object.fromEntries(m.agents.map((a) => [a.name, a.model])) };
    } catch (e) { error = e.status === 403 ? 'Only root admins manage the LLM providers.' : e.message; }
  }
  $effect(() => { load(); });

  async function act(fn, done) {
    busy = true;
    error = notice = '';
    try {
      const r = await fn();
      if (r.change) { go(`/c/garrison/config/${r.change}`); return; }
      notice = done;
      await load();
    } catch (e) { error = e.message; }
    busy = false;
  }
  const setKey = (name) => act(() => put(`/v1/models/providers/${name}/key`, { key: keys[name] || '' }), `Saved the key of ${name}. The agents use it within a minute.`).then(() => (keys[name] = ''));
  const dropKey = (name) => confirm(`Delete the key of ${name}?`) && act(() => del(`/v1/models/providers/${name}/key`), `Deleted the key of ${name}. The agents stop using it within a minute.`);
  const addProvider = () => act(() => post('/v1/models/providers', { ...add, include: add.include.split(/[\s,]+/).filter(Boolean) }), '');
  const choose = () => act(() => post('/v1/models/choice', choice), '');
  let offered = $derived(m ? Object.values(m.offered).flat() : []);
  // off marks a model offered but not turned on: choosing it turns it on.
  const off = (id) => (m.enabled.includes(id) ? '' : ' (off)');
</script>

<h1>Models</h1>
{#if notice}<p class="notice" data-testid="notice">{notice}</p>{/if}
{#if error}<p class="error" data-testid="error">{error}</p>{/if}
{#if m}
  {#if m.none}
    <div class="panel"><p class="empty">Garrison has no LLM providers yet: add one below.</p></div>
  {:else}
    <h2>Providers</h2>
    <ol class="feed panel" data-testid="providers">
      {#each m.providers as p (p.name)}
        <li class="g-agent" data-provider={p.name}>
          <span class="mark"></span>
          <div>
            <span class="title"><b>{p.name}</b>{p.url ? ' · ' + p.url : ''}</span>
            <div class="meta">
              {#if p.pending}<span class="status waiting">its change waits for a review</span>{:else}<span>{p.enabled} of {p.total} models on</span>{/if}
              {#if p.default}<span class="chip">the default's</span>{/if}
              <span>{p.key ? 'key stored' : 'no key stored'}</span>
            </div>
            <form class="inline" onsubmit={(e) => { e.preventDefault(); setKey(p.name); }}>
              <input type="password" bind:value={keys[p.name]} placeholder="a new key" autocomplete="new-password" aria-label="the key of {p.name}" />
              <button class="small" disabled={busy || !keys[p.name]}>Save the key</button>
              {#if p.key}<button type="button" class="small" disabled={busy} onclick={() => dropKey(p.name)}>Delete the key</button>{/if}
            </form>
          </div>
        </li>
      {/each}
    </ol>
    <p><small>Models are turned on in <a href={m.models_url}>models.yaml</a>.</small></p>
    {#if offered.length}
      <form class="panel form" onsubmit={(e) => { e.preventDefault(); choose(); }}>
        <h2>Which models the agents use</h2>
        <label>Default <select bind:value={choice.default}>{#each offered as id}<option value={id}>{id}{off(id)}</option>{/each}</select></label>
        {#each m.agents as a (a.name)}
          <label title={a.description}>@{a.name}
            <select bind:value={choice.agents[a.name]}><option value="">the default</option>{#each offered as id}<option value={id}>{id}{off(id)}</option>{/each}</select>
          </label>
        {/each}
        <label title="It says what is on a picture someone sends in a chat, for agents whose own model only reads. It must be a model that takes images.">Looks at pictures
          <select bind:value={choice.sees} data-testid="sees"><option value="">none</option>{#each offered as id}<option value={id}>{id}{off(id)}</option>{/each}</select></label>
        <button disabled={busy}>Propose</button>
        <small>One change, for a root admin to review.</small>
      </form>
    {/if}
  {/if}
  <form class="panel form" onsubmit={(e) => { e.preventDefault(); addProvider(); }}>
    <h2>Add a provider</h2>
    <label>Name <input bind:value={add.name} required placeholder="openrouter" /></label>
    <label>API <input type="url" bind:value={add.url} required placeholder="https://openrouter.ai/api/v1" /></label>
    <label>Key <input type="password" bind:value={add.key} required autocomplete="new-password" /></label>
    <label>Models <input bind:value={add.include} placeholder="patterns, e.g. qwen/*" /></label>
    <button disabled={busy}>Add</button>
    <small>The key is stored at once; the provider is proposed as a change.</small>
  </form>
{:else if !error}
  <p class="empty">Loading…</p>
{/if}
