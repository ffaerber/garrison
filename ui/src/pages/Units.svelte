<script>
  // The units: the person's, as unit.md lists them, or one unit as it is
  // now, and who decides on its changes. Its admins switch that: back to
  // people at once, to the agents as a change to approve.
  import { get, post } from '../lib/api.js';
  import { whoDecides } from '../lib/chat.js';
  let { unit, me, go } = $props();
  let u = $state(null);
  let error = $state('');
  let notice = $state('');
  let busy = $state(false);

  async function load() {
    try {
      u = await get(unit ? `/v1/units/${unit}` : '/v1/units');
    } catch (e) {
      error = e.status === 404 ? 'There is no such unit, or it is not yours to see.' : e.message;
    }
  }
  $effect(() => { load(); });

  // The unit's agents to talk to: its specialists. The commander, for all
  // of Garrison, is beside every page.
  let agents = $state([]);
  $effect(() => {
    if (unit) get(`/v1/chats/agents?unit=${unit}`).then((a) => (agents = a)).catch(() => (agents = []));
  });

  async function decide(to) {
    busy = true;
    error = notice = '';
    try {
      const r = await post(`/v1/units/${unit}/decide`, { decide: to });
      if (r.change) { go(`/c/${unit}/config/${r.change}`); return; }
      notice = 'The human in the loop is on: from now on, every change waits for an approval.';
      await load();
    } catch (e) {
      error = e.message;
    }
    busy = false;
  }
</script>

{#if unit}<a class="back" href="/units">← Units</a>{/if}
<h1>{unit || 'Your units'}</h1>
{#if me?.units?.length && !unit}
  <nav class="tabs units" aria-label="Units">
    {#each me.units as n}<a class="chip" href="/u/{n}">{n}</a>{/each}
  </nav>
{/if}
{#if notice}<p class="notice" data-testid="notice">{notice}</p>{/if}
{#if error}<p class="error" data-testid="error">{error}</p>{/if}
{#if u}
  {#if unit && u.decide}
    <div class="panel loop" data-testid="loop">
      {#if u.decide === 'people'}
        <p><b>Human in the loop: on.</b> Every change waits for a person's approval.</p>
        {#if u.may_decide}<button disabled={busy} onclick={() => decide('agents')}>Turn off…</button>
          <small>Proposes the change, for another admin to approve.</small>{/if}
      {:else}
        <p><b>Human in the loop: off.</b> The agents build, merge and deploy by themselves.</p>
        {#if u.may_decide}<button disabled={busy} onclick={() => decide('people')}>Turn on</button>
          <small>At once.</small>{/if}
      {/if}
    </div>
  {/if}
  {#if unit && agents.length}
    <section class="talk-to" data-testid="unit-agents">
      <h2>Talk to its agents</h2>
      <p class="muted">Privately: they work in {unit} as you. {whoDecides(unit, u.decide)}</p>
      <div class="agents">
        {#each agents as a (a.id)}
          <a class="panel agent" href="/u/{unit}/{a.name}"><b>{a.name}</b><span class="muted">{a.description}</span></a>
        {/each}
      </div>
    </section>
  {/if}
  <!-- unit.md as HTML, from the API, which escapes every text in it. -->
  <article class="panel md">{@html u.html}</article>
{:else if !error}
  <p class="empty">Loading…</p>
{/if}
