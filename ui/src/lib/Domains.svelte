<script>
  // The domains of a unit's own (docs/domains.md): what each stands for,
  // the DNS records to set and what Garrison sees of them. The unit's people
  // propose another or give one up; a person approves the change.
  import { post, del } from './api.js';
  import { domainSays } from './garrison.js';
  let { unit, domains, apps, may, open = false } = $props();
  let adding = $state(open);
  let domain = $state('');
  let app = $state('');
  let busy = $state(false);
  let error = $state('');
  let change = $state(0);
  // The apps with an address, in main: only those can have a domain.
  const choices = $derived(apps.filter((a) => a.environment === 'main' && a.urls?.length));

  async function propose(ask) {
    busy = true;
    error = '';
    change = 0;
    try { change = (await ask()).change; adding = false; domain = ''; } catch (e) { error = e.message; }
    busy = false;
  }
  const add = (e) => { e.preventDefault(); propose(() => post('/v1/domains', { unit, domain, app })); };
</script>

<div class="domains" data-domains={unit}>
  {#each domains as d (d.domain)}
    {@const [says, colour] = domainSays(d)}
    <div class="panel domain" data-domain={d.domain}>
      <div class="meta">
        {#if d.live}<a href="https://{d.domain}/"><b>{d.domain}</b></a>{:else}<b>{d.domain}</b>{/if}
        <span>for {d.app ? `the app ${d.app}` : 'the whole unit'}</span>
        <span class="status {colour}" data-testid="domain-state">{says}</span>
        {#if may}<button class="small" disabled={busy} onclick={() => propose(() => del(`/v1/domains/${unit}/${d.domain}`))}>Give up</button>{/if}
      </div>
      {#if d.state !== 'right'}
        <p data-testid="domain-detail">{d.detail}</p>
        {#if d.records?.length}
          <p>Set these records where you bought the domain, and remove others of the same names. Garrison looks every few minutes and does the rest.</p>
          <div class="table-wrap"><table class="where" data-testid="domain-records">
            <thead><tr><th>Name</th><th>Type</th><th>Leads to</th></tr></thead>
            <tbody>{#each d.records as r (r.name + ' ' + r.type + ' ' + r.to)}<tr><td><code>{r.name}</code></td><td>{r.type}</td><td><code>{r.to}</code></td></tr>{/each}</tbody>
          </table></div>
        {/if}
      {/if}
    </div>
  {/each}
  {#if change}<p class="notice" data-testid="domain-change">Proposed. It takes effect once <a href="/c/{unit}/config/{change}">the change</a> is approved and merged.</p>{/if}
  {#if error}<p class="error" data-testid="domain-error">{error}</p>{/if}
  {#if may && adding}
    <form class="linkline" onsubmit={add} data-testid="domain-form">
      <label>Domain <input name="domain" bind:value={domain} placeholder="freshdry.example" autocomplete="off" autocapitalize="none" spellcheck="false" required /></label>
      <label>for <select name="app" bind:value={app}>
        <option value="">the whole unit</option>
        {#each choices as a (a.app)}<option value={a.app}>the app {a.app}</option>{/each}
      </select></label>
      <button class="small" disabled={busy || !domain.trim()}>{busy ? 'Proposing…' : 'Propose'}</button>
      <span class="muted">You need to own the domain already.</span>
    </form>
  {:else if may}
    <button class="small" onclick={() => (adding = true)} data-testid="domain-add">Use a domain of your own…</button>
  {/if}
</div>
