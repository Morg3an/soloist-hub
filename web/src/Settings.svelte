<script lang="ts">
  import { live } from "./lib/live.svelte";

  const st = $derived(live.status);
  const s = $derived(st?.settings);
</script>

<h1 class="view-title">Settings</h1>
<p class="muted">
  Read-only for now. They are set when the hub starts (see <code>docs/security.md</code>).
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
