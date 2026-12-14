<script>
  // A VM's serial console, in the browser: a terminal (xterm.js) on the
  // API's WebSocket, which passes KubeVirt's console on as the person (for
  // the unit's people). Bytes both ways, as a serial line carries them.
  import { Terminal } from '@xterm/xterm';
  import '@xterm/xterm/css/xterm.css';
  import { base } from '../lib/api.js';
  import { consoleURL } from '../lib/garrison.js';
  let { unit, stack, vm } = $props();
  let box;
  let term = null;
  let ws = null;
  let status = $state('connecting');
  let why = $state('');

  function connect() {
    status = 'connecting';
    why = '';
    ws = new WebSocket(consoleURL(base, unit, stack, vm), ['plain.kubevirt.io']);
    ws.binaryType = 'arraybuffer';
    ws.onopen = () => { status = 'connected'; term.focus(); ws.send(new TextEncoder().encode('\r')); };
    ws.onmessage = (e) => term.write(typeof e.data === 'string' ? e.data : new Uint8Array(e.data));
    ws.onclose = (e) => {
      status = 'disconnected';
      why = e.wasClean ? '' : 'The connection broke, or the VM is not running.';
      ws = null;
    };
  }
  $effect(() => {
    term = new Terminal({ convertEol: false, cursorBlink: true, fontSize: 14, scrollback: 5000 });
    term.open(box);
    const input = term.onData((d) => ws?.readyState === WebSocket.OPEN && ws.send(new TextEncoder().encode(d)));
    connect();
    return () => { input.dispose(); ws?.close(); term.dispose(); };
  });
</script>

<h1>{vm} <span class="meta">· {stack} · console</span></h1>
<p class="meta">
  <a href="/apps">Apps</a> ·
  <a href="/apps/{unit}/{stack}/vms/{vm}">Screen</a> ·
  <span class="status {status === 'connected' ? 'ok' : status === 'connecting' ? 'running' : 'failed'}" data-testid="console-status">{status}</span>
  {#if status === 'disconnected'}<button class="small" onclick={connect}>Connect again</button>{/if}
</p>
{#if why}<p class="error" data-testid="error">{why}</p>{/if}
<div class="console panel" bind:this={box} data-testid="console"></div>
