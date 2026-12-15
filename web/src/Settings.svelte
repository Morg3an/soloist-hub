<script lang="ts">
  import { del, explain, post } from "./lib/api";
  import { live, loadStatus } from "./lib/live.svelte";

  const st = $derived(live.status);
  const s = $derived(st?.settings);
  let busy = $state(false);
  let error = $state("");

  // Spotify's page asks the person to agree, then sends the browser back to /oauth/callback.
  async function connect() {
    busy = true;
    error = "";
    try {
      const r = await post<{ url: string }>("/admin/spotify/login", {});
      location.assign(r.url);
    } catch (e) {
      error = explain(e);
      busy = false;
    }
  }

  async function disconnect() {
    if (!confirm("Disconnect the Spotify account? Search stops working until you connect again."))
      return;
    try {
      await del("/admin/spotify");
      await loadStatus();
    } catch (e) {
      error = explain(e);
    }
  }
</script>

<h1 class="view-title">Settings</h1>
{#if error}<p class="error" role="alert">{error}</p>{/if}

{#if st}
  <section class="card spotify">
    <h2>Spotify account</h2>
    {#if !st.spotify.configured}
      <p class="muted">
        Not set up. Search needs a Spotify app and a key for the hub; see
        <code>docs/security.md</code> (Web API).
      </p>
    {:else if st.spotify.connected}
      <p>
        Connected. Search, text commands and Library use this account. If Library asks for it,
        Connect again: Spotify asks you to agree to what's new, nothing stops meanwhile.
      </p>
      <button disabled={busy} onclick={connect}>Connect again</button>
      <button onclick={disconnect}>Disconnect</button>
    {:else}
      <p class="muted">
        Not connected. Spotify asks you to agree, then comes back here. Only works on this computer.
      </p>
      <button class="primary" disabled={busy} onclick={connect}>Connect Spotify</button>
    {/if}
  </section>
{/if}

<p class="muted">
  The rules below are set when the hub starts (see <code>docs/security.md</code>).
</p>

{#if st && s}
  <section class="card">
    <dl>
      <dt>Volume ceiling</dt>
      <dd>
        {st.max_volume}
        <span>Nobody can turn it higher, admin included (<code>serve -max-volume</code>).</span>
      </dd>
      <dt>Volume step</dt>
      <dd>
        {s.volume_step}
        <span>The most it can rise in one go, except for an admin on this computer.</span>
      </dd>
      <dt>Counts as a play</dt>
      <dd>
        {s.play_threshold_ms / 1000} s or half the song
        <span>
          A song you skip early, having started it from the beginning, counts as a skip; very short
          listens aren't saved.
        </span>
      </dd>
      <dt>Sign-in</dt>
      <dd>
        {s.session_idle_hours} h idle, {s.session_days} days at most
        <span>Then the browser pairs again.</span>
      </dd>
      <dt>Pairing codes</dt>
      <dd>{s.pairing_minutes} minutes, once</dd>
      <dt>Audit log</dt>
      <dd>{s.audit_days} days</dd>
    </dl>
  </section>
{/if}

<style>
  .error {
    color: var(--danger);
  }
  .spotify {
    margin-bottom: 16px;
  }
  .spotify p {
    margin: 0 0 12px;
  }
  dl {
    display: grid;
    grid-template-columns: minmax(120px, auto) 1fr;
    gap: 12px 24px;
    margin: 0;
  }
  dt {
    color: var(--fg-1);
  }
  dd {
    margin: 0;
    font-weight: 600;
  }
  dd span {
    display: block;
    color: var(--fg-1);
    font-size: 13px;
    font-weight: 400;
  }
  code {
    font-family: var(--mono);
    font-size: 13px;
  }
  @media (max-width: 480px) {
    dl {
      grid-template-columns: 1fr;
      gap: 4px;
    }
    dd {
      margin-bottom: 12px;
    }
  }
</style>
