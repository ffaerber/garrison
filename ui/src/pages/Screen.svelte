<script>
  // A VM's screen, in the browser: noVNC on the API's WebSocket, which
  // passes KubeVirt's VNC on as the person (for the unit's people). Its
  // keyboard is the VM's while the screen has the focus.
  import RFB from '@novnc/novnc';
  import { base } from '../lib/api.js';
  import { screenURL } from '../lib/garrison.js';
  let { unit, stack, vm } = $props();
  let box;
  let rfb = null;
  let status = $state('connecting');
  let why = $state('');

  function connect() {
    status = 'connecting';
    why = '';
    rfb = new RFB(box, screenURL(base, unit, stack, vm), { wsProtocols: ['plain.kubevirt.io'] });
    rfb.scaleViewport = true;
    rfb.addEventListener('connect', () => { status = 'connected'; rfb.focus(); });
    rfb.addEventListener('disconnect', (e) => {
      status = 'disconnected';
      why = e.detail.clean ? '' : 'The connection broke, or the VM is not running.';
      rfb = null;
    });
  }
  $effect(() => {
    connect();
    return () => rfb?.disconnect();
  });
</script>

<h1>{vm} <span class="meta">· {stack}</span></h1>
<p class="meta">
  <a href="/apps">Apps</a> ·
  <span class="status {status === 'connected' ? 'ok' : status === 'connecting' ? 'running' : 'failed'}" data-testid="screen-status">{status}</span>
  {#if status === 'connected'}<button class="small" onclick={() => rfb?.sendCtrlAltDel()}>Ctrl+Alt+Del</button>{/if}
  {#if status === 'disconnected'}<button class="small" onclick={connect}>Connect again</button>{/if}
</p>
{#if why}<p class="error" data-testid="error">{why}</p>{/if}
<div class="screen panel" bind:this={box} data-testid="screen"></div>
