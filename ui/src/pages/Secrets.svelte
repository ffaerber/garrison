<script>
  // A unit's secrets, by name: a value is set or deleted here and never
  // shown again; it is encrypted into the unit's config, and apps that use
  // it get it as they redeploy. Also a site's login and a service's API
  // key, for the agents.
  import { get, put, post, del } from '../lib/api.js';
  let s = $state(null);
  let ns = $state(new URLSearchParams(location.search).get('ns') || '');
  let error = $state('');
  let notice = $state('');
  let busy = $state(false);
  let secret = $state({ name: '', value: '' });
  let login = $state({ login: '', site: '', username: '', password: '' });
  let apikey = $state({ key: '', site: '', header: 'Authorization', value: '' });

  // In quotes, as markup reads {0,30} as code; the dash escaped, as browsers
  // read a pattern with the flag v.
  const NAME = '[a-z0-9]([a-z0-9\\-]{0,30}[a-z0-9])?';

  async function load() {
    try {
      s = await get('/v1/secrets' + (ns ? `?ns=${encodeURIComponent(ns)}` : ''));
      ns = s.ns;
    } catch (e) { error = e.message; }
  }
  $effect(() => { load(); });

  function pick() {
    history.replaceState({}, '', `/secrets?ns=${encodeURIComponent(ns)}`);
    load();
  }

  async function act(fn, after) {
    busy = true;
    error = notice = '';
    try {
      const r = await fn();
      after?.();
      await load(); // first the list, then that it is so
      notice = r.done === 'deleted' ? `Deleted ${r.name}.` : `Saved ${r.name}. Apps that use it get the new value as they redeploy, in a minute.`;
    } catch (e) { error = e.message; }
    busy = false;
  }
  const setSecret = () => act(() => put(`/v1/secrets/${ns}/${encodeURIComponent(secret.name)}`, { value: secret.value }), () => (secret = { name: '', value: '' }));
  const setLogin = () => act(() => post(`/v1/secrets/${ns}/logins`, login), () => (login = { login: '', site: '', username: '', password: '' }));
  const setKey = () => act(() => post(`/v1/secrets/${ns}/apikeys`, apikey), () => (apikey = { key: '', site: '', header: 'Authorization', value: '' }));
  const remove = (name) => confirm(`Delete ${name}? Apps that use it lose it as they redeploy.`) && act(() => del(`/v1/secrets/${ns}/${encodeURIComponent(name)}`));
</script>

<h1>Secrets</h1>
{#if notice}<p class="notice" data-testid="notice">{notice}</p>{/if}
{#if error}<p class="error" data-testid="error">{error}</p>{/if}
{#if s}
  {#if !s.units.length}
    <div class="panel"><p class="empty">You manage no unit's secrets: a unit's admins do.</p></div>
  {:else}
    <div class="filters">
      <select bind:value={ns} onchange={pick} aria-label="Unit">{#each s.units as u}<option value={u}>{u}</option>{/each}</select>
    </div>
    <ol class="feed panel" data-testid="secrets">
      {#each s.names as n (n)}
        <li class="g-code"><span class="mark"></span><div><code class="title">{n}</code></div>
          <button class="small" disabled={busy} onclick={() => remove(n)}>Delete</button></li>
      {:else}
        <li><span></span><p class="empty">{ns} has no secrets yet.</p></li>
      {/each}
    </ol>
    <form class="panel form setform" onsubmit={(e) => { e.preventDefault(); setSecret(); }}>
      <h2>Set a secret</h2>
      <label>Name <input name="name" bind:value={secret.name} required pattern={NAME} placeholder="db-password" title="lowercase letters, digits and dashes" autocomplete="off" /></label>
      <label>Value <input name="value" type="password" bind:value={secret.value} required autocomplete="new-password" /></label>
      <button disabled={busy}>Save</button>
    </form>
    <details class="panel form">
      <summary>A site's login, for the agents</summary>
      <form onsubmit={(e) => { e.preventDefault(); setLogin(); }}>
        <label>Name <input bind:value={login.login} required placeholder="forum" autocomplete="off" /></label>
        <label>Site <input type="url" bind:value={login.site} required placeholder="https://forum.example" /></label>
        <label>Username <input bind:value={login.username} required autocomplete="off" /></label>
        <label>Password <input type="password" bind:value={login.password} required autocomplete="new-password" /></label>
        <button disabled={busy}>Save the login</button>
        <small>Typed into the site's pages for the agents its logins.yaml names.</small>
      </form>
    </details>
    <details class="panel form">
      <summary>A service's API key, for the agents</summary>
      <form onsubmit={(e) => { e.preventDefault(); setKey(); }}>
        <label>Name <input bind:value={apikey.key} required placeholder="weather" autocomplete="off" /></label>
        <label>Service <input type="url" bind:value={apikey.site} required placeholder="https://api.weather.example" /></label>
        <label>Header <input bind:value={apikey.header} required /></label>
        <label>Key <input type="password" bind:value={apikey.value} required autocomplete="new-password" /></label>
        <button disabled={busy}>Save the key</button>
        <small>Added to the requests of the agents its apikeys.yaml names.</small>
      </form>
    </details>
  {/if}
{:else if !error}
  <p class="empty">Loading…</p>
{/if}
