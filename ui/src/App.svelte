<script>
  // The app: the header (who, the inbox's count, whether it is live) and
  // the page the address names. Links within the app change the address
  // without loading the page again; others open in a new window, so the
  // app stays open.
  import { onMount } from 'svelte';
  import { get, follow } from './lib/api.js';
  import { route, dashboard } from './lib/garrison.js';
  import Feed from './pages/Feed.svelte';
  import Inbox from './pages/Inbox.svelte';
  import EventPage from './pages/EventPage.svelte';
  import Change from './pages/Change.svelte';

  let where = $state(route(location.pathname));
  let me = $state(null);
  let error = $state('');
  let inbox = $state(null);
  let live = $state(false);
  // changed counts what the live feed brought: pages that show what waits
  // read it again when it changes.
  let changed = $state(0);
  const home = dashboard(location);

  let count = $derived(inbox ? inbox.questions.length + inbox.changes.length + inbox.broken.length : 0);

  async function loadInbox() {
    try { inbox = await get('/v1/inbox'); } catch { /* the page says it */ }
  }

  function go(path) {
    history.pushState({}, '', path);
    where = route(location.pathname);
    scrollTo(0, 0);
  }

  onMount(() => {
    get('/v1/me').then((m) => (me = m)).catch((e) => (error = e.message));
    loadInbox();
    // Anything new may change what waits: read it again, at most every
    // two seconds.
    let timer;
    const stop = follow('', 0, {
      onEvent: () => {
        clearTimeout(timer);
        timer = setTimeout(() => { changed++; loadInbox(); }, 2000);
      },
      onReset: () => { changed++; loadInbox(); },
      onState: (on) => (live = on),
    });
    const onPop = () => (where = route(location.pathname));
    const onClick = (ev) => {
      const a = ev.target.closest?.('a[href]');
      if (!a || a.target || ev.ctrlKey || ev.metaKey || ev.shiftKey || ev.button !== 0) return;
      if (a.origin === location.origin) { ev.preventDefault(); go(a.pathname); return; }
      if (/^https?:$/.test(a.protocol)) { a.target = '_blank'; a.rel = 'noopener'; }
    };
    addEventListener('popstate', onPop);
    document.addEventListener('click', onClick);
    return () => { stop(); removeEventListener('popstate', onPop); document.removeEventListener('click', onClick); };
  });

  $effect(() => {
    const names = { inbox: 'Inbox', event: 'Event', change: 'Change' };
    document.title = (names[where.page] ? names[where.page] + ' · ' : '') + 'Garrison';
  });
</script>

<header>
  <div class="bar">
    <a class="brand" href="/">Garrison</a>
    <nav class="nav">
      <a href="/" class:on={where.page === 'feed' || where.page === 'event'}>Feed</a>
      <a href="/inbox" class:on={where.page === 'inbox' || where.page === 'change'}>Inbox{#if count}<b class="count" data-testid="inbox-count">{count > 9 ? '9+' : count}</b>{/if}</a>
      <a href={home + '/'} title="Units, agents, apps, people, secrets and models are on the dashboard for now">Dashboard</a>
    </nav>
    <span class="live" class:off={!live} title={live ? 'Live: new events show as they happen' : 'Not live: connecting again'}><i></i>{live ? 'live' : 'offline'}</span>
    {#if me}<span class="who" data-testid="who">{me.person}{#if me.root} · root admin{/if}</span>{/if}
  </div>
</header>

<main>
  {#if error}
    <p class="error">{error}</p>
  {:else if where.page === 'inbox'}
    <Inbox {inbox} reload={loadInbox} />
  {:else if where.page === 'event'}
    {#key where.id}<EventPage id={where.id} />{/key}
  {:else if where.page === 'change'}
    {#key where.ns + where.repo + where.n}<Change ns={where.ns} repo={where.repo} n={where.n} {changed} done={loadInbox} />{/key}
  {:else}
    <Feed {me} {inbox} />
  {/if}
</main>
