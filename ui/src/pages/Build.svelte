<script>
  // One build of a repo (.garrison/build.yaml): its commit, branch and
  // state, each step's, and its log, the end of it when long. Read again
  // while it runs, and when the live feed tells of its repo.
  import { get } from '../lib/api.js';
  import { stateClass } from '../lib/garrison.js';
  let { ns, repo, id, touched } = $props();
  let b = $state(null);
  let error = $state('');

  async function load() {
    try {
      b = await get(`/v1/builds/${ns}/${repo}/${id}`);
    } catch (e) {
      error = e.status === 404 ? 'There is no such build, or it is not yours to see.' : e.message;
    }
  }
  $effect(() => { load(); });
  $effect(() => {
    if (!b || (b.state !== 'pending' && b.state !== 'running')) return;
    const t = setInterval(load, 5000);
    return () => clearInterval(t);
  });
  let seen = 0;
  $effect(() => {
    const t = touched;
    if (t.seq === seen) return;
    seen = t.seq;
    if (t.all || (t.change && t.change.unit === ns && t.change.repo === repo)) load();
  });
</script>

{#if error}<p class="error" data-testid="error">{error}</p>{/if}
{#if b}
  <div class="panel head" data-testid="build">
    <div class="meta"><span class="chip">{ns}/{repo}</span> build {b.id} of <code>{b.sha.slice(0, 12)}</code> on <code>{b.branch}</code></div>
    <h1><span class="status {stateClass(b.state)}">{b.state}</span></h1>
    {#if b.steps?.length}
      <h2>Steps</h2>
      <ul class="files">
        {#each b.steps as s}<li><span class="status {stateClass(s.state)}">{s.state}</span> {s.name}</li>{/each}
      </ul>
    {/if}
    <h2>Log</h2>
    {#if b.cut}<p class="hint">Only its end is shown.</p>{/if}
    {#if b.log}<pre class="log" data-testid="log">{b.log}</pre>{:else}<p class="muted">Nothing yet.</p>{/if}
  </div>
{:else if !error}
  <p class="empty">Loading…</p>
{/if}
