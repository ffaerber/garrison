<script>
  // The disks nothing uses, for root admins, and a pool of the ones chosen,
  // proposed as a change. Garrison takes none by itself; one that holds
  // something is erased only if the person says so for that disk.
  import { post } from './api.js';
  import { bytes, poolLayouts } from './garrison.js';
  let { spares, go } = $props();
  let chosen = $state({});
  let erase = $state({});
  let picked = $state('');
  let name = $state('');
  let busy = $state(false);
  let error = $state('');
  const key = (d) => `${d.machine}/${d.disk}`;
  let disks = $derived(spares.filter((d) => chosen[key(d)]));
  let machine = $derived(disks[0]?.machine);
  let layouts = $derived(poolLayouts(disks));
  let layout = $derived(layouts.some((l) => l.layout === picked) ? picked : layouts[0]?.layout);
  let unsure = $derived(disks.filter((d) => d.holds && !erase[key(d)]));
  async function ask(e) {
    e.preventDefault();
    [busy, error] = [true, ''];
    try {
      const r = await post('/v1/storage/pools', { machine, layout, name: name.trim(), disks: disks.map((d) => d.id), erase: disks.filter((d) => d.holds).map((d) => d.id) });
      go(`/c/garrison/config/${r.change}`);
    } catch (x) {
      error = x.message;
    } finally {
      busy = false;
    }
  }
</script>

<h2>Unused disks</h2>
<form class="panel spares" onsubmit={ask} data-testid="spares">
  <p class="muted">Garrison leaves these alone until you make a pool of them.</p>
  <ul class="disks">
    {#each spares as d (key(d))}
      <li data-spare={d.disk}>
        <label class="spare">
          <input type="checkbox" bind:checked={chosen[key(d)]} disabled={!d.id || (machine && machine !== d.machine)}>
          <span>{d.model || d.disk}</span>
          <span class="chip">{d.kind}</span>
          <span class="muted">{bytes(d.size)} · {d.machine} · {d.disk}</span>
        </label>
        {#if d.id}<code class="id">{d.id}</code>
        {:else}<span class="problem">It has no serial number, so Garrison could mistake it for another: no pool can be made of it.</span>{/if}
        {#if d.holds}
          <span class="risk">Holds {d.holds}</span>
          {#if chosen[key(d)]}
            <label class="spare"><input type="checkbox" bind:checked={erase[key(d)]} data-testid="spare-erase"> Erase everything on it, for good</label>
          {/if}
        {/if}
      </li>
    {/each}
  </ul>
  {#if disks.length}
    <div class="form machine-ask">
      <label>Kind of pool
        <select value={layout} onchange={(e) => (picked = e.target.value)} data-testid="pool-layout">
          {#each layouts as l (l.layout)}<option value={l.layout}>{l.text} About {bytes(l.room)} of room.</option>{/each}
        </select></label>
      <label>Name <input bind:value={name} placeholder="suggested from the disks" data-testid="pool-name"></label>
      <button class="primary" disabled={busy || unsure.length > 0} data-testid="pool-ask">Propose the pool</button>
    </div>
    <p class="hint">This opens a change. The pool is made once the change is merged.</p>
  {/if}
  {#if error}<p class="error" data-testid="pool-error">{error}</p>{/if}
</form>
