<script>
  // One agent's turn, step by step: what it thought and said, each tool
  // call with its arguments and result, its tokens and model.
  import { get, post } from '../lib/api.js';
  import { took, tokens, where } from '../lib/garrison.js';
  let { id } = $props();
  let t = $state(null);
  let error = $state('');
  get(`/v1/runs/${id}`).then((r) => (t = r)).catch((e) => (error = e.status === 404 ? 'There is no such turn, or it is not yours to see.' : e.message));
  // Make this an eval: the turn proposed as a case, with the tools' real
  // answers, to the unit's own evals.yaml (garrison's turns: the agent's).
  let made = $state(null);
  let making = $state(false);
  let evalError = $state('');
  async function makeEval() {
    making = true;
    evalError = '';
    try {
      made = await post(`/v1/runs/${id}/eval`);
    } catch (e) {
      evalError = e.message;
    } finally {
      making = false;
    }
  }
  // args indents a tool call's arguments when they are JSON.
  const args = (s) => { try { return JSON.stringify(JSON.parse(s), null, 2); } catch { return s; } };
</script>

<a class="back" href="/agents">← Agents</a>
{#if error}
  <p class="error">{error}</p>
{:else if t}
  <div class="panel head">
    <h1>{t.task || 'A turn'}</h1>
    <dl>
      <dt>Agent</dt><dd><a class="ag" href="/agents/{t.agent}">@{t.agent}</a></dd>
      <dt>Status</dt><dd class="status {t.status}">{t.status}</dd>
      <dt>Where</dt><dd>{where(t)}{#if t.person}, for {t.person}{/if}</dd>
      <dt>When</dt><dd>{new Date(t.at).toLocaleString()} · took {took(t, Date.now())}</dd>
      {#if t.model}<dt>Model</dt><dd>{t.model}{tokens(t) ? ' · ' + tokens(t) : ''}</dd>{/if}
      {#if t.chain}<dt>Chain</dt><dd>{t.chain}</dd>{/if}
      {#if t.parent}<dt>Asked by</dt><dd><a href="/runs/{t.parent}">turn {t.parent}</a></dd>{/if}
    </dl>
    {#if t.status !== 'running'}
      <div class="actions">
        {#if made}
          <span>Proposed as a case: <a href="/c/{made.unit}/{made.repo}/{made.number}">{made.unit}/{made.repo}#{made.number}</a>. Write there what must hold of the turn.</span>
        {:else}
          <button disabled={making} onclick={makeEval} title="Propose this turn as a case of the agent's evals, with the tools' real answers">Make this an eval</button>
        {/if}
        {#if evalError}<span class="error">{evalError}</span>{/if}
      </div>
    {/if}
  </div>
  <ol class="steps">
    {#each t.steps || [] as s, i (i)}
      <li class="step {s.kind}" class:err={s.error}>
        {#if s.kind === 'tool'}
          <div class="label">calls <b>{s.tool}</b></div><pre>{args(s.text)}</pre>
        {:else if s.kind === 'result'}
          <div class="label">{s.tool} {s.error ? 'failed' : 'answered'}</div><pre>{s.text}</pre>
        {:else if s.kind === 'thinking'}
          <div class="label">thinks</div><p>{s.text}</p>
        {:else if s.kind === 'context'}
          <div class="label">was told</div><pre>{s.text}</pre>
        {:else if s.kind === 'error'}
          <div class="label">the turn failed</div><p>{s.text}</p>
        {:else}
          <div class="label">says</div><p>{s.text}</p>
        {/if}
      </li>
    {:else}
      <li class="empty">No steps recorded.</li>
    {/each}
  </ol>
{:else}
  <p class="empty">Loading…</p>
{/if}
