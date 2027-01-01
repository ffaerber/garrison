<script>
  // Tokens: the person's own tokens for git over HTTPS. A new one's secret
  // is shown once, with how to clone with it; the list shows only its
  // last four characters. Deleting one stops git taking it at once.
  import { get, post, del } from './api.js';
  let t = $state(null);
  let error = $state('');
  let made = $state(null);
  let name = $state('');
  let program = $state(false); // a limited token, for a program
  let repos = $state([]);
  let days = $state(90);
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
  const make = () => act(async () => { made = await post('/v1/tokens', program ? { name, repos, days: Number(days) } : { name }); name = ''; repos = []; });
  const day = (at) => new Date(at).toLocaleDateString();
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
  <label>It may
    <select name="token-kind" bind:value={program}>
      <option value={false}>do what I may do</option>
      <option value={true}>only propose changes, for a program</option>
    </select>
  </label>
  {#if program}
    <label>for
      <select name="token-days" bind:value={days}><option value={7}>a week</option><option value={30}>30 days</option><option value={90}>90 days</option><option value={365}>a year</option></select>
    </label>
    <fieldset class="checks" data-testid="token-repos">
      <legend>in these repos</legend>
      {#each t?.repos || [] as r (r)}<label><input type="checkbox" value={r} bind:group={repos} /> {r}</label>{:else}<p class="empty">You may write to no repo yet.</p>{/each}
    </fieldset>
  {/if}
  <button disabled={busy || !name.trim() || (program && !repos.length)}>Make a token</button>
</form>
<p class="hint"><code>main</code> takes no pushes. <code>git push origin HEAD:refs/for/main</code> proposes your commits, and they are merged by themselves once their build passed and an agent read them. A program of yours, such as a coding agent on your computer, gets a token of its own that only proposes: you merge what it makes.</p>
{#if t}
  <ol class="feed panel" data-testid="tokens">
    {#each t.tokens as x (x.id)}
      <li class="g-code">
        <span class="mark"></span>
        <div>
          <span class="title">{x.name}</span>
          <div class="meta"><span>…{x.last4}</span><span>made {new Date(x.created).toLocaleString()}</span>{#if x.expires}<span>ends {day(x.expires)}</span>{/if}{#if x.repos?.length}<span>only proposes to {x.repos.join(', ')}</span>{/if}</div>
        </div>
        <button class="small" disabled={busy} onclick={() => remove(x.id)}>Delete</button>
      </li>
    {:else}
      <li><span></span><p class="empty">No tokens.</p></li>
    {/each}
  </ol>
{/if}
