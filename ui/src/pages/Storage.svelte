<script>
  // Where data is: each machine's pools with the drives under them, then
  // every volume and share the person may see with its pool, filtered by
  // pool ("what is on the drive without DRAM?").
  import { get } from '../lib/api.js';
  import { bytes, drives } from '../lib/garrison.js';
  import Machine from '../lib/Machine.svelte';
  import Spares from '../lib/Spares.svelte';
  let { root = false, go } = $props();
  let data = $state(null);
  let error = $state('');
  let pool = $state('');
  $effect(() => {
    get('/v1/storage').then((d) => (data = d)).catch((e) => (error = e.message));
  });
  let pools = $derived(data?.pools || []);
  let shown = $derived((data?.volumes || []).filter((v) => !pool || `${v.machine}/${v.pool}` === pool));
  const of = (v) => pools.find((p) => p.machine === v.machine && p.name === v.pool);
  // smart: what the drive says of itself, where it says it (-1: not).
  const smart = (d) => {
    const m = d.smart;
    if (!m) return '';
    const parts = [m.healthy ? 'SMART ok' : 'SMART failing'];
    if (m.wear >= 0) parts.push(`${m.wear}% worn`);
    if (m.temperature >= 0) parts.push(`${m.temperature} °C`);
    return ' · ' + parts.join(', ');
  };
</script>

<h1>Storage</h1>
{#if root}<Machine {go} />{/if}
{#if error}<p class="error" data-testid="error">{error}</p>{/if}
{#if data}
  <h2>Pools</h2>
  {#if pools.length}
    <div class="pools">
      {#each pools as p (p.machine + '/' + p.name)}
        <div class="panel pool" data-pool="{p.machine}/{p.name}">
          <div class="pool-head">
            <b class="pool-name">{p.name}</b>
            {#if p.class}<span class="chip">{p.class}</span>{/if}
            <span class="status {p.health === 'ONLINE' ? 'ok' : 'failed'}">{(p.health || 'unknown').toLowerCase()}</span>
            <span class="muted machine">{p.machine}</span>
          </div>
          {#if p.size}
            <div class="use" title="{bytes(p.allocated)} of {bytes(p.size)}"><i style="width: {Math.min(100, (100 * p.allocated) / p.size)}%"></i></div>
            <div class="meta">{bytes(p.allocated)} of {bytes(p.size)} used{#if p.reserved}, {bytes(p.reserved)} of it kept free for headroom and the platform{/if}</div>
          {/if}
          {#if p.risk}<div class="risk">At risk: {p.risk}</div>{/if}
          <ul class="disks">
            {#each p.disks || [] as d (d.disk)}
              <li data-disk={d.disk} class:trouble={d.trouble?.length}>
                <span>{d.model || d.disk}
                  {#if d.state && d.state !== 'ONLINE'}<span class="status failed" data-testid="disk-state">{d.state.toLowerCase()}</span>{/if}</span>
                <span class="meta">{d.kind}{d.link ? ' · ' + d.link : ''}{d.kind !== 'file' ? ' · ' + d.disk : ''}{smart(d)}</span>
                {#if d.id}<code class="id">{d.id}</code>{/if}
                {#each d.trouble || [] as t}<span class="problem" data-testid="disk-trouble">{t}</span>{/each}</li>
            {:else}
              <li class="muted">No disks known yet: each machine reports them every minute.</li>
            {/each}
          </ul>
        </div>
      {/each}
    </div>
  {:else}
    <div class="panel"><p class="empty">No pools known yet: each machine reports them every minute.</p></div>
  {/if}

  {#if data.spares?.length}<Spares spares={data.spares} {go} />{/if}

  <h2>Where is what</h2>
  <div class="filters">
    <label for="pool-filter" class="muted">Pool</label>
    <select id="pool-filter" bind:value={pool}>
      <option value="">every pool</option>
      {#each pools as p (p.machine + '/' + p.name)}<option value="{p.machine}/{p.name}">{p.machine}/{p.name}</option>{/each}
    </select>
    {#if !data.all}<span class="hint">The volumes of your units.</span>{/if}
  </div>
  <div class="panel table-wrap">
    <table class="where">
      <thead><tr><th>Unit</th><th>App</th><th>Volume</th><th>Pool</th><th>Drives</th><th class="num">Data</th><th class="num">Snapshots</th></tr></thead>
      <tbody>
        {#each shown as v (v.machine + '/' + v.dataset)}
          <tr data-volume="{v.unit}/{v.app || 'share'}/{v.name}">
            <td>{v.unit}</td>
            <td>{v.kind === 'share' ? 'share' : v.app}</td>
            <td><b>{v.name}</b></td>
            <td>{v.machine}/{v.pool}</td>
            <td class="muted">{drives(of(v))}</td>
            <td class="num" class:full={v.quota && v.live / v.quota > 0.9}>{bytes(v.live ?? v.used)}{v.quota ? ' of ' + bytes(v.quota) : ''}</td>
            <td class="num muted">{v.snapshots ? bytes(v.snapshots) : ''}</td>
          </tr>
        {:else}
          <tr><td colspan="7" class="empty">No data of yours here.</td></tr>
        {/each}
      </tbody>
    </table>
  </div>
{:else if !error}
  <p class="empty">Loading…</p>
{/if}
