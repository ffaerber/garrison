<script>
  // Notifications: the person's devices that Garrison tells of what is new
  // in the inbox, and turning it on for this one, with what it is for
  // (docs/notifications.md).
  import { get, post, del } from './api.js';
  import { KINDS, ability, deviceName, deviceID, keyBytes, sameKey } from './push.js';

  let p = $state(null); // the key and the devices
  let mine = $state(''); // this browser's device, if it is on
  let chosen = $state({ waits: true, done: true, alerts: true });
  let error = $state('');
  let said = $state('');
  let busy = $state(false);
  let can = $state(ability(window));

  // subscription is this browser's, if it has one that Garrison can use.
  async function subscription() {
    const reg = await navigator.serviceWorker?.getRegistration('/');
    const sub = await reg?.pushManager?.getSubscription();
    return sub && p && sameKey(sub.options?.applicationServerKey, p.key) ? sub : null;
  }

  async function load() {
    p = await get('/v1/push');
    const sub = can ? null : await subscription();
    const id = sub ? await deviceID(sub.endpoint) : '';
    const d = p.devices.find((x) => x.id === id);
    mine = d ? id : '';
    if (d) chosen = Object.fromEntries(KINDS.map((k) => [k.id, d.kinds.includes(k.id)]));
  }
  $effect(() => { load().catch((e) => (error = e.message)); });

  async function act(fn) {
    busy = true;
    error = said = '';
    try { await fn(); } catch (e) { error = e.message; }
    busy = false;
  }
  const kinds = () => KINDS.map((k) => k.id).filter((k) => chosen[k]);

  async function keep(sub) {
    const j = sub.toJSON();
    await post('/v1/push', { endpoint: sub.endpoint, p256dh: j.keys.p256dh, auth: j.keys.auth, name: deviceName(navigator.userAgent), kinds: kinds() });
    await load();
  }

  const turnOn = () => act(async () => {
    // Asked first: a browser shows its question only right after the click.
    const answer = await Notification.requestPermission();
    can = ability(window);
    if (answer !== 'granted') {
      if (!can) error = 'Your browser was not allowed to show notifications, so nothing was turned on.';
      return;
    }
    await navigator.serviceWorker.register('/sw.js', { scope: '/' });
    const reg = await navigator.serviceWorker.ready;
    const old = await reg.pushManager.getSubscription();
    if (old && !sameKey(old.options?.applicationServerKey, p.key)) await old.unsubscribe();
    let sub;
    try {
      sub = await reg.pushManager.subscribe({ userVisibleOnly: true, applicationServerKey: keyBytes(p.key) });
    } catch {
      throw new Error('This browser could not reach its maker’s push service, or has it turned off.');
    }
    await keep(sub);
    await post(`/v1/push/${mine}/try`);
    said = 'It is on. A first message is on its way to this device.';
  });

  // change keeps what this device is told of, once it is on.
  const change = () => { if (mine && kinds().length) act(async () => { const sub = await subscription(); if (sub) await keep(sub); }); };

  const remove = (id) => act(async () => {
    await del(`/v1/push/${id}`);
    if (id === mine) await (await subscription())?.unsubscribe();
    await load();
  });
  const attempt = () => act(async () => { await post(`/v1/push/${mine}/try`); said = 'Sent. It shows within seconds.'; });
</script>

<h2>Notifications</h2>
{#if error}<p class="error" data-testid="push-error">{error}</p>{/if}
{#if said}<p class="notice" data-testid="push-said">{said}</p>{/if}
{#if p}
  <div class="panel form notify" data-testid="push">
    {#if can === 'home-screen'}
      <p>On an iPhone or iPad, put Garrison on the home screen first: tap <b>Share</b>, then <b>Add to Home Screen</b>, and open it from there. Then turn notifications on here.</p>
    {:else if can === 'blocked'}
      <p>This browser blocks Garrison’s notifications. Allow them for this page in the browser’s settings, then reload.</p>
    {:else if can === 'insecure'}
      <p>Notifications need a certificate this browser trusts.</p>
    {:else if can === 'none'}
      <p>This browser cannot show notifications.</p>
    {:else}
      <p>{mine ? 'Garrison tells you on this device when:' : 'Be told on this device, also while Garrison is closed, when:'}</p>
      {#each KINDS as k (k.id)}
        <label class="kind"><input type="checkbox" bind:checked={chosen[k.id]} disabled={busy || (mine && chosen[k.id] && kinds().length === 1)} onchange={change} data-kind={k.id} /> <span><b>{k.says}</b> <span class="muted">{k.more}</span></span></label>
      {/each}
      <p class="muted">The message itself says little, as it shows on a locked screen.</p>
      {#if mine}
        <button onclick={attempt} disabled={busy}>Send a test</button>
      {:else}
        <button class="primary" onclick={turnOn} disabled={busy || !kinds().length}>Turn on for this device</button>
      {/if}
    {/if}
  </div>
  {#if p.devices.length}
    <ol class="feed panel" data-testid="push-devices">
      {#each p.devices as d (d.id)}
        <li class="g-code">
          <span class="mark"></span>
          <div>
            <span class="title">{d.name}{d.id === mine ? ' (this one)' : ''}</span>
            <div class="meta"><span>since {new Date(d.at).toLocaleDateString()}</span></div>
          </div>
          <button class="small" disabled={busy} onclick={() => remove(d.id)}>{d.id === mine ? 'Turn off' : 'Remove'}</button>
        </li>
      {/each}
    </ol>
  {/if}
{/if}
