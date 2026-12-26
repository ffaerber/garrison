<script>
  // The main machine's own system, for root admins: what it runs, the
  // versions of Talos it may go to, and an update, proposed as a change.
  // While one goes on it looks again and again; the API is away while the
  // machine restarts.
  import { get, post } from './api.js';
  import { machineState } from './garrison.js';
  let { go } = $props();
  let m = $state(null);
  let away = $state(false);
  let error = $state('');
  let version = $state('');
  let at = $state('');
  let busy = $state(false);
  let how = $derived(machineState(m?.update));
  $effect(() => {
    let timer;
    let gone = false;
    const look = async () => {
      try {
        const r = await get('/v1/machine');
        if (gone) return;
        [m, away] = [r, false];
        if (!r.offers.some((o) => o.version === version)) version = r.offers[0]?.version || '';
      } catch {
        away = true;
      }
      if (!gone) timer = setTimeout(look, away || (m?.update && !machineState(m.update).over) ? 5000 : 60000);
    };
    look();
    return () => { gone = true; clearTimeout(timer); };
  });
  async function ask(e) {
    e.preventDefault();
    [busy, error] = [true, ''];
    try {
      const r = await post('/v1/machine/update', { version, ...(at && { at: new Date(at).toISOString() }) });
      go(`/c/garrison/config/${r.change}`);
    } catch (x) {
      error = x.message;
    } finally {
      busy = false;
    }
  }
</script>

{#if m}
  <h2>Machine</h2>
  <div class="panel machine-system" data-testid="machine">
    <div class="pool-head">
      <b>{m.name}</b>
      <span data-testid="machine-system">{m.system}</span>
      <span class="muted machine">kernel {m.kernel}</span>
    </div>
    {#if away && how && !how.over}
      <p data-testid="machine-update"><span class="status running">restarting</span> The machine does not answer right now, as it restarts.</p>
    {:else if how}
      <p data-testid="machine-update"><span class="status {how.status}">{m.update.phase}</span> {how.text}</p>
    {/if}
    {#if !m.talos}
      <p class="muted">This system updates itself, not through Garrison.</p>
    {:else if !how || how.over}
      {#if m.asked}<p data-testid="machine-asked">Talos {m.asked} will be installed from {new Date(m.at).toLocaleString()} on.</p>{/if}
      {#if m.offers.length}
        <form class="form machine-ask" onsubmit={ask}>
          <label>Update to
            <select bind:value={version} data-testid="machine-version">
              {#each m.offers as o (o.version)}<option value={o.version}>Talos {o.version}, of {o.published}</option>{/each}
            </select></label>
          <label>not before <input type="datetime-local" bind:value={at} data-testid="machine-at"></label>
          <button class="primary" disabled={busy || !version} data-testid="machine-ask">Propose the update</button>
          <a href={m.offers.find((o) => o.version === version)?.notes} target="_blank" rel="noopener">What is new</a>
        </form>
        <p class="hint">Without a time it begins once the change is merged. Everything stops for a minute or two while the machine restarts. If the new version does not start, or not everything runs on it, the one before comes back by itself.</p>
      {:else}
        <p class="muted">No newer version is known; Garrison looks once a day.</p>
      {/if}
      {#if error}<p class="error" data-testid="machine-error">{error}</p>{/if}
    {/if}
  </div>
{/if}
