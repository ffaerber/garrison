<script>
  // The apps the person may see, by unit, garrison's first: each
  // environment, its addresses, whether it runs, its VMs and their
  // screens; a snapshot of its data now, links that open it without an
  // account and domains of its own, for the unit's people.
  import { get, post, del } from '../lib/api.js';
  import { asksDomains, asksForFile, asksToShare, byUnit, whoOpens } from '../lib/garrison.js';
  import Domains from '../lib/Domains.svelte';
  let apps = $state(null);
  let own = $state({ domains: [], units: [] }); // the units' own domains
  const wanted = asksDomains(location.search);
  let error = $state('');
  let notice = $state('');
  let busy = $state('');
  let sharing = $state(asksToShare(location.search)); // <unit>/<app> whose links are shown
  let days = $state(7);
  let file = $state(asksForFile(location.search)); // of a file browser: all the link opens
  let made = $state(null); // a link just made, shown once
  const id = (a) => `${a.unit}/${a.app}`;

  function openShare(a) {
    sharing = sharing === id(a) ? '' : id(a);
    made = null;
    days = 7;
    file = '';
  }
  async function share(a) {
    busy = a.stack;
    error = notice = '';
    made = null;
    try {
      made = { app: id(a), title: file ? file.split('/').pop() : a.app === 'web' ? a.unit : a.app, file, ...(await post(`/v1/apps/${a.unit}/${a.stack}/links`, file ? { days, file } : { days })) };
      await load();
    } catch (e) { error = 'The link was not made: ' + e.message; }
    busy = '';
  }
  async function takeBack(link) {
    error = notice = '';
    made = null;
    try { await del(`/v1/apps/links/${link.id}`); notice = 'The link no longer works.'; await load(); } catch (e) { error = e.message; }
  }
  const copy = () => navigator.clipboard?.writeText(made.link);
  const send = () => navigator.share({ title: made.title, url: made.link }).catch(() => {});

  async function load() {
    try { apps = await get('/v1/apps'); } catch (e) { error = e.message; }
    // The apps are shown without them too.
    own = await get('/v1/domains').catch(() => own);
  }
  $effect(() => { load(); const t = setInterval(load, 30_000); return () => clearInterval(t); });

  async function act(a, vm, action) {
    busy = vm.name;
    error = notice = '';
    try { notice = (await post(`/v1/apps/${a.unit}/${a.stack}/vms/${vm.name}/${action}`)).message; } catch (e) { error = `The VM did not ${action}: ` + e.message; }
    busy = '';
    setTimeout(load, 2000);
  }

  async function snapshot(a) {
    busy = a.stack;
    error = notice = '';
    try { notice = (await post(`/v1/apps/${a.unit}/${a.stack}/snapshot`)).message; } catch (e) { error = 'The snapshot failed: ' + e.message; }
    busy = '';
  }
</script>

<h1>Apps</h1>
{#if notice}<p class="notice" data-testid="notice">{notice}</p>{/if}
{#if error}<p class="error" data-testid="error">{error}</p>{/if}
{#if apps}
  {#each byUnit(apps) as u (u.name)}
    <h2>{u.name}</h2>
    <ol class="feed panel">
      {#each u.apps as a (a.app + '/' + a.environment)}
        <li class="g-deploy s-{a.state === 'up' ? 'none' : a.state === 'starting' ? 'running' : 'failed'}" data-app="{a.unit}/{a.app}/{a.environment}">
          <span class="mark {a.state === 'up' ? '' : a.state === 'starting' ? 'running' : 'failed'}"></span>
          <div>
            <span class="title"><b>{a.app}</b> · {a.environment}</span>
            <div class="meta">
              <span class="status {a.state === 'up' ? 'ok' : a.state === 'starting' ? 'running' : 'failed'}">{a.state}</span>
              <span>{a.running} of {a.desired} running</span>
              {#if a.unit !== 'garrison'}<span data-testid="access">for {whoOpens(a.access)}</span>{/if}
              {#each a.urls || [] as url}<a href={url}>{url.replace(/^https:\/\//, '').replace(/\/$/, '')}</a>{/each}
            </div>
            {#if a.share && sharing === id(a)}
              <div class="share" data-testid="share">
                {#if a.files}
                  <p class="linkline"><label class="grow">One file of the library <input name="file" bind:value={file} placeholder="videos/strawberries.mp4" maxlength="1000" /></label></p>
                {/if}
                {#if file}
                  <p>Whoever has the link sees and downloads <b>{file}</b> without an account, also if the link is passed on, and nothing else. You can take it back at any time.</p>
                  <p class="muted">A JPEG photo goes without the place and time it was taken. Videos and other files go as they are: a phone may have written the place into them.</p>
                {:else}<p>{#if a.files}Left empty, the link opens the whole library. {/if}Whoever has the link opens <b>{a.app}</b> without an account and uses it as a guest, also if the link is passed on. It opens nothing else of Garrison. You can take it back at any time.</p>{/if}
                <p class="linkline">
                  <label>It works for <select bind:value={days} name="days">
                    <option value={1}>a day</option><option value={7}>a week</option><option value={30}>a month</option><option value={90}>three months</option>
                  </select></label>
                  <button class="small" disabled={busy === a.stack} onclick={() => share(a)} data-testid="make-link">{busy === a.stack ? 'Making…' : 'Make the link'}</button>
                </p>
                {#if made && made.app === id(a)}
                  <p class="linkline" data-testid="made"><code>{made.link}</code>
                    <button class="small" onclick={copy}>Copy</button>
                    {#if made.file}<a href={made.link} data-testid="look">Look at it</a>{/if}
                    {#if navigator.share}<button class="small" onclick={send}>Send…</button>{/if}
                    <span class="muted">Shown only now.</span></p>
                {/if}
                {#each a.links || [] as l (l.id)}
                  <div class="meta" data-link={l.id}><span>{l.file ? `${l.file}, a link by ${l.by}` : `a link by ${l.by}`}</span><span>works until {new Date(l.expires).toLocaleString()}</span>
                    <button class="small" onclick={() => takeBack(l)}>Take back</button></div>
                {/each}
              </div>
            {/if}
            {#each a.vms || [] as vm (vm.name)}
              <div class="meta" data-vm={vm.name}>
                <span>VM <b>{vm.name}</b></span>
                <span class="status {vm.ready ? 'ok' : 'running'}">{vm.status.toLowerCase()}</span>
                {#if vm.stopped}<span class="muted" title="It stays stopped across deploys until started.">stopped by {vm.stopped.split(' ')[0]}</span>{/if}
                {#if a.screen && vm.ready}<a href="/apps/{a.unit}/{a.stack}/vms/{vm.name}" data-testid="vm-screen">Screen</a>
                  <a href="/apps/{a.unit}/{a.stack}/vms/{vm.name}/console" data-testid="vm-console">Console</a>{/if}
                {#if a.screen}
                  {#if vm.status === 'Stopped'}<button class="small" disabled={busy === vm.name} onclick={() => act(a, vm, 'start')} data-testid="vm-start">Start</button>
                  {:else}<button class="small" disabled={busy === vm.name} onclick={() => act(a, vm, 'stop')} data-testid="vm-stop">Stop</button>
                    <button class="small" disabled={busy === vm.name} onclick={() => act(a, vm, 'restart')} data-testid="vm-restart">Restart</button>{/if}
                {/if}
              </div>
            {/each}
          </div>
          {#if a.share || a.snapshot}<div class="does">
            {#if a.share}<button class="small" onclick={() => openShare(a)} data-testid="share-button">Share{a.links?.length ? ` (${a.links.length})` : ''}</button>{/if}
            {#if a.snapshot}<button class="small" disabled={busy === a.stack} onclick={() => snapshot(a)}>{busy === a.stack ? 'Taking…' : 'Snapshot now'}</button>{/if}
          </div>{/if}
        </li>
      {/each}
    </ol>
    {#if own.units.includes(u.name) || own.domains.some((d) => d.unit === u.name)}
      <Domains unit={u.name} apps={u.apps} may={own.units.includes(u.name)} open={wanted === u.name}
        domains={own.domains.filter((d) => d.unit === u.name)} />
    {/if}
  {:else}
    <div class="panel"><p class="empty">No apps you may see.</p></div>
  {/each}
{:else if !error}
  <p class="empty">Loading…</p>
{/if}
