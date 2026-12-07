<script>
  // What the agents did, turn by turn: each agent's latest, or one
  // agent's. A turn opens step by step.
  import { get } from '../lib/api.js';
  import { ago, took, tokens, where } from '../lib/garrison.js';
  let { agent } = $props();
  let groups = $state(null);
  let error = $state('');
  const now = Date.now();
  $effect(() => {
    get('/v1/agents' + (agent ? `?agent=${encodeURIComponent(agent)}` : '')).then((g) => (groups = g)).catch((e) => (error = e.message));
  });
</script>

{#if agent}<a class="back" href="/agents">← Agents</a>{/if}
<h1>{agent ? '@' + agent : 'Agents'}</h1>
{#if error}<p class="error">{error}</p>{/if}
{#if groups}
  {#each groups as g (g.agent)}
    {#if !agent}<h2><a class="ag" href="/agents/{g.agent}">@{g.agent}</a></h2>{/if}
    <ol class="feed panel">
      {#each g.runs as t (t.id)}
        <li class="g-agent s-{t.status}" data-run={t.id}>
          <span class="mark {t.status === 'ok' ? '' : t.status}"></span>
          <div>
            <a class="title" href="/runs/{t.id}">{t.task || 'a turn'}</a>
            <div class="meta">
              {#if t.status !== 'ok'}<span class="status {t.status}">{t.status}</span>{/if}
              <span>{where(t)}</span>
              {#if t.person}<span class="pe">for {t.person}</span>{/if}
              <span>{took(t, now)}</span>
              {#if t.calls}<span>{t.calls} tool call{t.calls === 1 ? '' : 's'}</span>{/if}
              {#if tokens(t)}<span>{tokens(t)}</span>{/if}
              {#if t.chain}<span class="chip">chain {t.chain}</span>{/if}
            </div>
          </div>
          <span class="when">{ago(now, Date.parse(t.at))}</span>
        </li>
      {/each}
    </ol>
    {#if g.more}<a class="more" href="/agents/{g.agent}">All of @{g.agent}'s turns</a>{/if}
  {:else}
    <div class="panel"><p class="empty">No turns you may see yet.</p></div>
  {/each}
{:else if !error}
  <p class="empty">Loading…</p>
{/if}
