<script>
  // Tokens: the person's own tokens for git over HTTPS. A new one's secret
  // is shown once, with how to clone with it; the list shows only its
  // last four characters. Deleting one stops git taking it at once.
  import { get, post, del } from './api.js';
  let t = $state(null);
  let error = $state('');
  let made = $state(null);
  let name = $state('');
  let busy = $state(false);

  async function load() {
    try { t = await get('/v1/tokens'); } catch (e) { error = e.message; }
  }
  $effect(() => { load(); });

  async function act(fn) {
    busy = true;
    error = '';
    try { await fn(); await load(); } catch (e) { error = e.message; }
    busy = false;
  }
  const make = () => act(async () => { made = await post('/v1/tokens', { name }); name = ''; });
  const remove = (id) => act(async () => { made = null; await del(`/v1/tokens/${id}`); });
  const copy = () => navigator.clipboard?.writeText(made.secret);
</script>

<h2>Your tokens for git</h2>
{#if error}<p class="error" data-testid="token-error">{error}</p>{/if}
{#if made}
  <div class="notice" data-testid="token">
    <p>The token {made.name}. Copy it now: it is shown only once.</p>
    <p class="linkline"><code>{made.secret}</code> <button class="small" onclick={copy}>Copy</button></p>
    {#if t}<p>git asks for a username and password: give <code>{t.user}</code> and this token, e.g. for <code>git clone {t.clone}</code>.</p>{/if}
  </div>
{/if}
<form class="panel form" onsubmit={(e) => { e.preventDefault(); make(); }}>
  <label>For <input name="token-name" bind:value={name} placeholder="e.g. laptop" maxlength="100" required /></label>
  <button disabled={busy || !name.trim()}>Make a token</button>
</form>
<p class="hint"><code>main</code> takes no pushes. <code>git push origin HEAD:refs/for/main</code> proposes your commits, and they are merged by themselves once their build passed.</p>
{#if t}
  <ol class="feed panel" data-testid="tokens">
    {#each t.tokens as x (x.id)}
      <li class="g-code">
        <span class="mark"></span>
        <div>
          <span class="title">{x.name}</span>
          <div class="meta"><span>…{x.last4}</span><span>made {new Date(x.created).toLocaleString()}</span></div>
        </div>
        <button class="small" disabled={busy} onclick={() => remove(x.id)}>Delete</button>
      </li>
    {:else}
      <li><span></span><p class="empty">No tokens.</p></li>
    {/each}
  </ol>
{/if}
