<script>
  // The app: the header (who, the inbox's count, whether it is live) and
  // the page the address names. Links within the app change the address
  // without loading the page again; others open in a new window, so the
  // app stays open.
  import { onMount } from 'svelte';
  import { get, follow } from './lib/api.js';
  import { route, touches } from './lib/garrison.js';
  import Feed from './pages/Feed.svelte';
  import Inbox from './pages/Inbox.svelte';
  import EventPage from './pages/EventPage.svelte';
  import Change from './pages/Change.svelte';
  import Build from './pages/Build.svelte';
  import Units from './pages/Units.svelte';
  import Apps from './pages/Apps.svelte';
  import Storage from './pages/Storage.svelte';
  import Agents from './pages/Agents.svelte';
  import Run from './pages/Run.svelte';
  import People from './pages/People.svelte';
  import Secrets from './pages/Secrets.svelte';
  import Models from './pages/Models.svelte';
  import Talk from './pages/Talk.svelte';
  import Commander from './lib/Commander.svelte';

  let where = $state(route(location.pathname));
  let me = $state(null);
  let error = $state('');
  let inbox = $state(null);
  let live = $state(false);
  // touched is what the newest event from the live feed concerns
  // (touches): an open change reads itself again only if it is one of its
  // own; seq tells two alike apart. A reset touches everything.
  let touched = $state({ seq: 0, change: null, all: false });
  // notices are what the live feed says at once: a question to the
  // person, something that failed. Each goes after a while.
  let notices = $state([]);

  // The commander beside every page, open as the person left it. On a phone
  // it lies over the page (app.css), so a page that opens, e.g. by a tap on a
  // notification, closes it, and it does not open by itself.
  const narrow = () => matchMedia('(max-width: 900px)').matches;
  let commander = $state(null); // its agent, if the person may talk to it
  let side = $state(false);
  try { side = localStorage.getItem('garrison.commander') === 'open' && !narrow(); } catch { /* no storage */ }
  $effect(() => {
    try { localStorage.setItem('garrison.commander', side ? 'open' : 'closed'); } catch { /* no storage */ }
  });

  let count = $derived(inbox ? inbox.questions.length + inbox.changes.length + inbox.broken.length : 0);

  async function loadInbox() {
    try { inbox = await get('/v1/inbox'); } catch { /* the page says it */ }
  }

  function tell(n) {
    const id = Math.random();
    notices = [...notices.slice(-2), { ...n, id }];
    setTimeout(() => (notices = notices.filter((x) => x.id !== id)), 10000);
  }

  function go(path) {
    if (narrow()) side = false;
    history.pushState({}, '', path);
    where = route(location.pathname);
    scrollTo(0, 0);
  }

  // opened counts the pages a notification opened here: part of a chat's
  // key, so another chat of the same agent replaces the one on screen.
  let opened = $state(0);

  onMount(() => {
    get('/v1/me').then((m) => (me = m)).catch((e) => {
      // Someone without an account yet: the dashboard's first visit makes
      // it, and brings them back here.
      if (e.body?.first_visit) { location.href = e.body.first_visit; return; }
      error = e.message;
    });
    loadInbox();
    get('/v1/chats/agents').then((list) => {
      commander = list.find((a) => a.name === 'commander')?.id || null;
    }).catch(() => {});
    // Each event refreshes what it touches: the inbox, at most every
    // second, if what waits may have changed; an open change, if it is
    // its own.
    let timer;
    const stop = follow('', 0, {
      onEvent: (e) => {
        const t = touches(e, me);
        if (t.change) touched = { seq: touched.seq + 1, change: t.change, all: false };
        if (t.notice) tell(t.notice);
        if (t.inbox) {
          clearTimeout(timer);
          timer = setTimeout(loadInbox, 1000);
        }
      },
      onReset: () => { touched = { seq: touched.seq + 1, change: null, all: true }; loadInbox(); },
      onState: (on) => (live = on),
    });
    const onPop = () => (where = route(location.pathname));
    const onClick = (ev) => {
      const a = ev.target.closest?.('a[href]');
      if (!a || a.target || ev.ctrlKey || ev.metaKey || ev.shiftKey || ev.button !== 0) return;
      if (a.origin === location.origin) { ev.preventDefault(); go(a.pathname + a.search); return; }
      if (/^https?:$/.test(a.protocol)) { a.target = '_blank'; a.rel = 'noopener'; }
    };
    const onTap = (ev) => { if (typeof ev.data?.open === 'string' && /^\/(?!\/)/.test(ev.data.open)) { opened++; go(ev.data.open); } };
    navigator.serviceWorker?.addEventListener('message', onTap); // from public/sw.js
    addEventListener('popstate', onPop);
    document.addEventListener('click', onClick);
    return () => { stop(); removeEventListener('popstate', onPop); navigator.serviceWorker?.removeEventListener('message', onTap); document.removeEventListener('click', onClick); };
  });

  $effect(() => {
    const names = { inbox: 'Inbox', event: 'Event', change: 'Change', build: 'Build', units: 'Units', apps: 'Apps', agents: 'Agents', run: 'Turn',
      people: 'People', secrets: 'Secrets', models: 'Models', talk: 'Chat', screen: 'Screen', console: 'Console' };
    document.title = (names[where.page] ? names[where.page] + ' · ' : '') + 'Garrison';
  });
</script>

<header>
  <div class="bar">
    <a class="brand" href="/" aria-label="Garrison"><svg width="26" height="26" viewBox="0 0 34 34" aria-hidden="true"><polygon points="17,2 32,10 32,24 17,32 2,24 2,10" fill="none" stroke="var(--accent)" stroke-width="2"/><polygon points="17,9 25,13.5 25,20.5 17,25 9,20.5 9,13.5" fill="var(--accent)" opacity="0.25"/><circle cx="17" cy="17" r="3" fill="var(--accent)"/></svg>GARRISON</a>
    <nav class="nav">
      <a href="/" class:on={where.page === 'feed' || where.page === 'event'}>Feed</a>
      <a href="/inbox" class:on={where.page === 'inbox' || where.page === 'change'}>Inbox{#if count}<b class="count" data-testid="inbox-count">{count > 9 ? '9+' : count}</b>{/if}</a>
      <a href="/units" class:on={where.page === 'units' || where.page === 'talk'}>Units</a>
      <a href="/agents" class:on={where.page === 'agents' || where.page === 'run'}>Agents</a>
      <a href="/apps" class:on={where.page === 'apps' || where.page === 'screen' || where.page === 'console'}>Apps</a>
      <a href="/storage" class:on={where.page === 'storage'}>Storage</a>
      <a href="/people" class:on={where.page === 'people'}>People</a>
      <a href="/secrets" class:on={where.page === 'secrets'}>Secrets</a>
      {#if me?.root}<a href="/models" class:on={where.page === 'models'}>Models</a>{/if}
    </nav>
    <span class="live" class:off={!live} title={live ? 'Live: new events show as they happen' : 'Not live: connecting again'}><i></i>{live ? 'live' : 'offline'}</span>
    {#if commander}<button class="ghost ask" class:on={side} onclick={() => (side = !side)} aria-pressed={side} data-testid="commander-toggle">Commander</button>{/if}
    {#if me}<span class="who" data-testid="who">{me.person}{me.root ? ' · root admin' : ''}</span>{/if}
  </div>
</header>

<div class="page" class:with-side={side && commander}>
<main>
  {#if error}
    <p class="error">{error}</p>
  {:else if where.page === 'inbox'}
    <Inbox {inbox} reload={loadInbox} />
  {:else if where.page === 'event'}
    {#key where.id}<EventPage id={where.id} />{/key}
  {:else if where.page === 'talk'}
    {#key `${where.unit}/${where.agent}/${opened}`}<Talk unit={where.unit} agent={where.agent} />{/key}
  {:else if where.page === 'units'}
    {#key where.unit}<Units unit={where.unit} {me} {go} />{/key}
  {:else if where.page === 'apps'}
    <Apps />
  {:else if where.page === 'storage'}
    <Storage root={me?.root} {go} />
  {:else if where.page === 'console'}
    <!-- xterm.js only where a console is opened. -->
    {#await import('./pages/Console.svelte') then { default: Console }}
      {#key where.unit + where.stack + where.vm}<Console unit={where.unit} stack={where.stack} vm={where.vm} />{/key}
    {/await}
  {:else if where.page === 'screen'}
    <!-- noVNC only where a screen is opened: it is most of the app's size. -->
    {#await import('./pages/Screen.svelte') then { default: Screen }}
      {#key where.unit + where.stack + where.vm}<Screen unit={where.unit} stack={where.stack} vm={where.vm} />{/key}
    {/await}
  {:else if where.page === 'agents'}
    {#key where.agent}<Agents agent={where.agent} />{/key}
  {:else if where.page === 'run'}
    {#key where.id}<Run id={where.id} />{/key}
  {:else if where.page === 'people'}
    <People />
  {:else if where.page === 'secrets'}
    <Secrets />
  {:else if where.page === 'models'}
    <Models {go} />
  {:else if where.page === 'build'}
    {#key where.ns + where.repo + where.id}<Build ns={where.ns} repo={where.repo} id={where.id} {touched} />{/key}
  {:else if where.page === 'change'}
    {#key where.ns + where.repo + where.n}<Change ns={where.ns} repo={where.repo} n={where.n} {touched} done={loadInbox} />{/key}
  {:else}
    <Feed {me} {inbox} />
  {/if}
</main>
{#if commander}<Commander agent={commander} bind:open={side} />{/if}
</div>

{#if notices.length}
  <aside class="toasts" data-testid="toasts" aria-live="polite">
    {#each notices as n (n.id)}
      <a class="toast {n.tone}" href={n.link}>{n.text}</a>
    {/each}
  </aside>
{/if}
