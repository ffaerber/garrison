<script>
  // The apps the person may see, by unit, garrison's first: each
  // environment, its addresses, whether it runs, its VMs and their
  // screens; a snapshot of its data now, for the unit's people.
  import { get, post } from '../lib/api.js';
  import { byUnit } from '../lib/garrison.js';
  let apps = $state(null);
  let error = $state('');
  let notice = $state('');
  let busy = $state('');

  async function load() {
    try { apps = await get('/v1/apps'); } catch (e) { error = e.message; }
  }
  $effect(() => { load(); });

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
      {#each u.apps as a (a.stack + a.environment)}
        <li class="g-deploy s-{a.state === 'up' ? 'none' : a.state === 'starting' ? 'running' : 'failed'}" data-app="{a.unit}/{a.app}/{a.environment}">
          <span class="mark {a.state === 'up' ? '' : a.state === 'starting' ? 'running' : 'failed'}"></span>
          <div>
            <span class="title"><b>{a.app}</b> · {a.environment}</span>
            <div class="meta">
              <span class="status {a.state === 'up' ? 'ok' : a.state === 'starting' ? 'running' : 'failed'}">{a.state}</span>
              <span>{a.running} of {a.desired} running</span>
              {#each a.urls || [] as url}<a href={url}>{url.replace(/^https:\/\//, '').replace(/\/$/, '')}</a>{/each}
            </div>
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
          {#if a.snapshot}<button class="small" disabled={busy === a.stack} onclick={() => snapshot(a)}>{busy === a.stack ? 'Taking…' : 'Snapshot now'}</button>{/if}
        </li>
      {/each}
    </ol>
  {:else}
    <div class="panel"><p class="empty">No apps you may see.</p></div>
  {/each}
{:else if !error}
  <p class="empty">Loading…</p>
{/if}
