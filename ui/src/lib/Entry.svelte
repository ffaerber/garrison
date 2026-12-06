<script>
  // One line of the feed: what happened, where, who, how it went, when.
  import { group, said, ago } from './garrison.js';
  let { e, now, fresh = false, here = false } = $props();
  let at = $derived(Date.parse(e.at));
</script>

<li class="g-{group(e.kind)} s-{e.status || 'none'}" class:fresh class:this={here} data-id={e.id} data-kind={e.kind}>
  <span class="mark {e.status}"></span>
  <div>
    <a class="title" href="/e/{e.id}">{e.title}</a>
    <div class="meta">
      {#if e.status && e.status !== 'ok' && e.status !== 'info'}<span class="status {e.status}">{said(e.status)}</span>{/if}
      {#if e.unit}<span class="chip">{e.unit}{#if e.repo}/{e.repo}{/if}{#if e.pr} #{e.pr}{/if}</span>{/if}
      {#if e.agent}<span class="ag">{e.agent}</span>{/if}
      {#if e.actor}<span class="pe">{e.actor}</span>{/if}
      <span class="kind">{e.kind}</span>
    </div>
  </div>
  <time class="when" datetime={e.at} title={new Date(at).toLocaleString()}>{ago(now, at)}</time>
</li>
