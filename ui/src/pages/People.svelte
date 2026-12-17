<script>
  // People: links for new people, which the inviter sends by hand (Garrison
  // sends no mail), into a unit with a role; links to set a new password,
  // for root admins; the open links, which can be revoked; and, for root
  // admins, everyone who signs in. Below, the person's own tokens for git.
  import { get, post, del } from '../lib/api.js';
  import Tokens from '../lib/Tokens.svelte';
  let p = $state(null);
  let error = $state('');
  let made = $state(null); // a link just made, shown once
  let notice = $state('');
  let form = $state({ unit: '', role: 'member', note: '' });
  let busy = $state(false);

  async function load() {
    try {
      p = await get('/v1/people');
      if (!p.root && !form.unit && p.units.length) form.unit = p.units[0];
    } catch (e) { error = e.message; }
  }
  $effect(() => { load(); });

  async function act(fn) {
    busy = true;
    error = notice = '';
    made = null;
    try { await fn(); await load(); } catch (e) { error = e.message; }
    busy = false;
  }
  const invite = () => act(async () => { made = await post('/v1/invites', form); form.note = ''; });
  const reset = (name) => act(async () => { made = await post(`/v1/people/${encodeURIComponent(name)}/reset`); });
  const revoke = (id) => act(async () => { await del(`/v1/invites/${id}`); notice = 'The link no longer works.'; });
  const copy = () => navigator.clipboard?.writeText(made.link);
</script>

<h1>People</h1>
{#if notice}<p class="notice" data-testid="notice">{notice}</p>{/if}
{#if error}<p class="error" data-testid="error">{error}</p>{/if}
{#if made}
  <div class="notice" data-testid="link">
    <p>The link for {made.for}. Send it yourself: it is shown only now, and works once.</p>
    <p class="linkline"><code>{made.link}</code> <button class="small" onclick={copy}>Copy</button></p>
  </div>
{/if}
{#if p}
  {#if p.root || p.units.length}
    <form class="panel form" onsubmit={(e) => { e.preventDefault(); invite(); }}>
      <h2>Invite someone</h2>
      <label>Into
        <select name="unit" bind:value={form.unit}>
          {#if p.root}<option value="">no unit</option>{/if}
          {#each p.units as u}<option value={u}>{u}</option>{/each}
        </select>
      </label>
      {#if form.unit}
        <label>as <select name="role" bind:value={form.role}><option value="member">member</option><option value="admin">admin</option></select></label>
      {/if}
      <label>For <input name="note" bind:value={form.note} placeholder="whom, in your words" maxlength="200" /></label>
      <button disabled={busy}>Make the link</button>
      {#if form.unit}<small>Joining proposes them in {form.unit}'s members, for its admins to approve.</small>{/if}
    </form>
  {/if}
  <h2>Open links</h2>
  <ol class="feed panel" data-testid="invites">
    {#each p.invites as i (i.id)}
      <li class="g-review">
        <span class="mark"></span>
        <div>
          <span class="title">{i.kind === 'reset' ? `a new password for ${i.username}` : i.unit ? `a new ${i.role} of ${i.unit}` : 'a new person'}{i.note ? ` (${i.note})` : ''}</span>
          <div class="meta"><span>by {i.by}</span><span>works until {new Date(i.expires).toLocaleString()}</span></div>
        </div>
        <button class="small" disabled={busy} onclick={() => revoke(i.id)}>Revoke</button>
      </li>
    {:else}
      <li><span></span><p class="empty">No open links.</p></li>
    {/each}
  </ol>
  {#if p.root}
    <h2>Everyone who signs in</h2>
    <ol class="feed panel" data-testid="people">
      {#each p.people as x (x.username)}
        <li class="g-agent">
          <span class="mark"></span>
          <div>
            <span class="title pe">{x.username}</span>
            <div class="meta">{#if x.email}<span>{x.email}</span>{/if}{#if x.root}<span class="chip">root admin</span>{/if}{#if !x.enabled}<span class="status failed">disabled</span>{/if}</div>
          </div>
          <button class="small" disabled={busy} onclick={() => reset(x.username)}>Password link</button>
        </li>
      {/each}
    </ol>
  {/if}
{:else if !error}
  <p class="empty">Loading…</p>
{/if}
<Tokens />
