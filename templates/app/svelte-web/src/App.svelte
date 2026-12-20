<script>
  // The app's one page so far: who signed in, and whether the page is
  // live. What the app shows is for the unit's people and agents to write:
  // fetch with get/post (lib/api.js), and fetch again on the API's events
  // (lib/live.js).
  import { onMount } from 'svelte';
  import { get } from './lib/api.js';
  import { live } from './lib/live.js';

  let me = $state(null);
  let error = $state('');
  let connected = $state(false);

  async function load() {
    try {
      me = await get('/me');
      error = '';
    } catch (e) {
      error = e.message;
    }
  }

  onMount(() => {
    const events = live((name) => {
      if (name === 'hello') {
        connected = true;
        load();
      }
    });
    return events.stop;
  });
</script>

<main>
  <h1>{{repo}}</h1>
  {#if error}
    <p class="error">{error}</p>
  {:else if me}
    <p>Hello, {me.name}.</p>
  {/if}
  <p data-testid="live">{connected ? 'live' : 'connecting…'}</p>
</main>
