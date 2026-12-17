<script>
  // A change's diff, file by file: the lines it adds and removes, with
  // their numbers, read from /v1/changes/.../diff when the person asks for
  // it (a diff can be long). Beside the plain words of the change's page,
  // so nobody needs another tool to see what a change does.
  import { get } from '../lib/api.js';
  import { diffSummary } from '../lib/garrison.js';
  let { ns, repo, n } = $props();
  let files = $state(null);
  let error = $state('');
  let loading = $state(false);

  async function load() {
    loading = true;
    error = '';
    try {
      files = (await get(`/v1/changes/${ns}/${repo}/${n}/diff`)).files;
    } catch (e) {
      error = e.message;
    }
    loading = false;
  }
  const mark = { add: '+', del: '−', same: ' ' };
</script>

{#if files === null}
  <button class="more" data-testid="show-diff" disabled={loading} onclick={load}>{loading ? 'Loading…' : 'Show the lines it changes'}</button>
  {#if error}<p class="error">{error}</p>{/if}
{:else}
  <div class="diff" data-testid="diff">
    <p class="muted">{diffSummary(files)}</p>
    {#each files as f}
      <details open={files.length <= 8} data-file={f.path}>
        <summary>
          <code>{f.old_path && f.status === 'renamed' ? `${f.old_path} → ${f.path}` : f.path}</code>
          <span class="muted">{f.status}</span>
          {#if f.added}<span class="plus">+{f.added}</span>{/if}
          {#if f.removed}<span class="minus">−{f.removed}</span>{/if}
        </summary>
        {#if f.binary}
          <p class="muted note">Not text: its contents are not shown.</p>
        {:else if !f.hunks.length && !f.cut}
          <p class="muted note">No lines change.</p>
        {/if}
        {#if f.hunks.length}
          <div class="lines">
            <table>
              {#each f.hunks as h}
                <tbody>
                  <tr class="hunk"><td colspan="3">{h.header || '…'}</td></tr>
                  {#each h.lines as l}
                    <tr class={l.kind}>
                      <td class="num">{l.old || ''}</td>
                      <td class="num">{l.new || ''}</td>
                      <td class="text"><span class="sign">{mark[l.kind]}</span>{l.text}</td>
                    </tr>
                  {/each}
                </tbody>
              {/each}
            </table>
          </div>
        {/if}
        {#if f.cut}<p class="muted note" data-testid="cut">The rest is too long to show here.</p>{/if}
      </details>
    {/each}
  </div>
{/if}
