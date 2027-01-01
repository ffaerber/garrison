<script>
  // The inbox: everything waiting for the person. It is read again when the
  // live feed brings anything (App).
  import { ago } from '../lib/garrison.js';
  import { get } from '../lib/api.js';
  import Entry from '../lib/Entry.svelte';
  import Notify from '../lib/Notify.svelte';
  let { inbox, reload } = $props();
  let now = $state(Date.now());
  // unread: the person's chats an agent wrote in since they last opened them
  // (a routine's question, a follow-up on a change).
  let unread = $state([]);
  async function chats() {
    try {
      unread = (await get('/v1/chats')).filter((c) => c.unread);
    } catch { unread = []; }
  }
  $effect(() => { reload(); chats(); });
  // chatLink opens a chat on its agent's page.
  const chatLink = (c) => `/u/${c.agent.split('/')[0]}/${c.agent.split('/')[1]}?chat=${c.id}`;
</script>

<h1>Inbox</h1>
{#if !inbox}
  <p class="empty">Loading…</p>
{:else if !inbox.questions.length && !inbox.changes.length && !inbox.broken.length && !unread.length}
  <div class="panel"><p class="empty" data-testid="inbox-empty">Nothing waits for you.</p></div>
{:else}
  {#if unread.length}
    <h2>New in your chats</h2>
    <ol class="feed panel" data-testid="unread">
      {#each unread as c (c.id)}
        <li class="g-agent">
          <span class="mark unread"></span>
          <div>
            <a class="title" href={chatLink(c)}>{c.title || 'A chat'}</a>
            <div class="meta"><span class="ag">{c.agent}</span></div>
          </div>
          <span class="when">{ago(now, Date.parse(c.updated))}</span>
        </li>
      {/each}
    </ol>
  {/if}
  {#if inbox.questions.length}
    <h2>Questions for you</h2>
    <ol class="feed panel" data-testid="questions">
      {#each inbox.questions as e (e.id)}
        <li class="g-agent s-waiting">
          <span class="mark waiting"></span>
          <div>
            <a class="title" href={e.link || `/e/${e.id}`}>{e.title}</a>
            {#if e.detail}<p class="detail">{e.detail}</p>{/if}
            <div class="meta">{#if e.agent}<span class="ag">{e.agent}</span>{/if}{#if e.unit}<span class="chip">{e.unit}</span>{/if}{#if e.link}<a class="answer" href={e.link}>Answer in the chat</a>{/if}</div>
          </div>
          <span class="when">{ago(now, Date.parse(e.at))}</span>
        </li>
      {/each}
    </ol>
  {/if}
  {#if inbox.changes.length}
    <h2>Changes</h2>
    <ol class="feed panel" data-testid="changes">
      {#each inbox.changes as c (c.unit + '/' + c.repo + '/' + c.number)}
        <li class="g-review" data-change="{c.unit}/{c.repo}#{c.number}">
          <span class="mark"></span>
          <div>
            <a class="title" href="/c/{c.unit}/{c.repo}/{c.number}">{c.title}</a>
            <div class="meta">
              <span class="chip">{c.unit}/{c.repo} #{c.number}</span>
              <span class="pe">{c.author}</span>
              {#if c.mine}<span class="status waiting">yours, waiting</span>{:else if c.approved}<span class="status">you approved</span>{:else}<span class="status waiting">for you</span>{/if}
            </div>
          </div>
          <span class="when">{ago(now, Date.parse(c.created))}</span>
        </li>
      {/each}
    </ol>
  {/if}
  {#if inbox.broken.length}
    <h2>Broken</h2>
    <ol class="feed panel" data-testid="broken">
      {#each inbox.broken as e (e.id)}<Entry {e} {now} />{/each}
    </ol>
  {/if}
{/if}
<Notify />
