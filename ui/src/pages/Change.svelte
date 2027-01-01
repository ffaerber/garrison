<script>
  // One change, a pull request: what it does and who approved it, and the
  // buttons to approve and merge it as the person. The Git server decides whether
  // they may; the API says why not, in plain words.
  import { get, post } from '../lib/api.js';
  import { changeActions, concerns, stateClass } from '../lib/garrison.js';
  import Diff from '../lib/Diff.svelte';
  let { ns, repo, n, touched, done } = $props();
  let c = $state(null);
  let builds = $state([]);
  let error = $state('');
  let notice = $state('');
  let busy = $state(false);

  async function load() {
    try {
      c = await get(`/v1/changes/${ns}/${repo}/${n}`);
      builds = await get(`/v1/changes/${ns}/${repo}/${n}/builds`).catch(() => []);
    } catch (e) {
      error = e.status === 404 ? 'There is no such change, or it is not yours to see.' : e.message;
    }
  }

  async function act(action, label) {
    busy = true;
    error = notice = '';
    try {
      c = await post(`/v1/changes/${ns}/${repo}/${n}/${action}`);
      notice = c.merged ? 'You merged it.' : action === 'hold' ? 'It waits for someone to merge it.' : c.auto ? 'It is merged as soon as its build passed.' : 'You approved it.';
    } catch (e) {
      error = e.message;
      await load();
    }
    busy = false;
    done();
  }

  // Read it again when the live feed brought something of its own: a
  // check, an approval, a merge, its repo's pipeline.
  let seen = 0;
  $effect(() => {
    const t = touched;
    if (t.seq === seen) return;
    seen = t.seq;
    if (!busy && (t.all || concerns(t.change, ns, repo, n))) load();
  });
  $effect(() => { load(); });
</script>

<a class="back" href="/inbox">← Inbox</a>
{#if notice}<p class="notice" data-testid="notice">{notice}</p>{/if}
{#if error}<p class="error" data-testid="error">{error}</p>{/if}
{#if c}
  <div class="panel head">
    <div class="meta"><span class="chip">{c.unit}/{c.repo} #{c.number}</span> into <code>{c.base}</code> · proposed as <span class="pe">{c.author}</span>{#if c.via} by their program <span class="pe">{c.via}</span>{/if}</div>
    <h1>{c.title}</h1>
    {#if c.merged}<p class="status ok">merged</p>{:else if c.closed}<p class="status failed">closed</p>{/if}
    {#if c.waits}<p class="waits" data-testid="waits">{c.waits}</p>{/if}
    {#if c.deploys && !c.merged && !c.closed}<p class="hint">Merging it deploys it.</p>{/if}
    {#if c.body}<pre>{c.body}</pre>{/if}
    <h2>What it changes</h2>
    <ul class="files">
      {#each c.files as f}<li><code>{f.path}</code> <span class="muted">{f.status}</span>{#if f.what} — {f.what}{/if}</li>{/each}
    </ul>
    <Diff {ns} {repo} {n} />
    <h2>Approvals and checks</h2>
    <ul class="files">
      {#if c.no_approval}<li>Its branch asks for no approval.</li>{/if}
      {#each c.approvals as a}<li><span class="pe">{a}</span> approved</li>{/each}
      {#each c.checks as k}<li><span class="status {k.state === 'success' ? 'ok' : k.state === 'pending' ? 'waiting' : 'failed'}">{k.state}</span> {k.name}{#if k.detail} — {k.detail}{/if}</li>{/each}
      {#if !c.approvals.length && !c.checks.length && !c.no_approval}<li class="muted">None yet.</li>{/if}
    </ul>
    {#if builds.length}
      <h2>Builds</h2>
      <ul class="files" data-testid="builds">
        {#each builds as b (b.id)}
          <li><span class="status {stateClass(b.state)}">{b.state}</span> <a href="/b/{ns}/{repo}/{b.id}">build {b.id}</a> of <code>{b.sha.slice(0, 12)}</code>{#if b.steps?.length} — {b.steps.map((s) => `${s.name}: ${s.state}`).join(', ')}{/if}</li>
        {/each}
      </ul>
    {/if}
    <div class="actions">
      {#each changeActions(c) as [action, label], i}
        <button class:primary={i === 0 && action !== 'hold'} disabled={busy} onclick={() => act(action, label)}>{label}</button>
      {/each}
    </div>
  </div>
{:else if !error}
  <p class="empty">Loading…</p>
{/if}
