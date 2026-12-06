<script>
  // One event and its thread: its pull request's and commits' events, a
  // routine's calls.
  import { get } from '../lib/api.js';
  import { said } from '../lib/garrison.js';
  import Entry from '../lib/Entry.svelte';
  let { id } = $props();
  let data = $state(null);
  let error = $state('');
  const now = Date.now();
  get(`/v1/events/${id}`).then((d) => (data = d)).catch((e) => (error = e.status === 404 ? 'There is no such event, or it is not yours to see.' : e.message));
</script>

<a class="back" href="/">← Feed</a>
{#if error}
  <p class="error">{error}</p>
{:else if data}
  {@const e = data.event}
  <div class="panel head">
    <h1>{e.title}</h1>
    <dl>
      <dt>When</dt><dd>{new Date(e.at).toLocaleString()}</dd>
      {#if e.status}<dt>Status</dt><dd class="status {e.status}">{said(e.status)}</dd>{/if}
      <dt>Kind</dt><dd>{e.kind} · from {e.source}</dd>
      {#if e.unit}<dt>Where</dt><dd>{e.unit}{#if e.repo}/{e.repo}{/if}{#if e.pr} #{e.pr}{/if}</dd>{/if}
      {#if e.actor}<dt>Who</dt><dd>{e.actor}</dd>{/if}
      {#if e.agent}<dt>Agent</dt><dd>{e.agent}</dd>{/if}
      {#if e.started_by}<dt>Started by</dt><dd>{e.started_by}</dd>{/if}
      {#if e.commit}<dt>Commit</dt><dd><code>{e.commit.slice(0, 12)}</code></dd>{/if}
      {#if e.link}<dt>Link</dt><dd><a href={e.link}>{e.link}</a></dd>{/if}
      {#if e.pr && e.unit && e.repo}<dt>Change</dt><dd><a href="/c/{e.unit}/{e.repo}/{e.pr}">its card</a></dd>{/if}
    </dl>
    {#if e.detail}<pre>{e.detail}</pre>{/if}
  </div>
  {#if data.thread.length > 1}
    <h2>Its thread</h2>
    <ol class="feed panel">
      {#each data.thread as t (t.id)}<Entry e={t} {now} here={t.id === e.id} />{/each}
    </ol>
  {/if}
{:else}
  <p class="empty">Loading…</p>
{/if}
