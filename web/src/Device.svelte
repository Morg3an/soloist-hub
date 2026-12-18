<script lang="ts">
  import { live, loadStatus } from "./lib/live.svelte";
  import { dateOnly, since } from "./lib/format";
  import { send } from "./lib/player.svelte";

  const DAY = 86_400_000;
  const RING = 2 * Math.PI * 40;

  // Counters move while this view is open.
  $effect(() => {
    void loadStatus();
    const t = setInterval(loadStatus, 5_000);
    return () => clearInterval(t);
  });

  const snap = $derived(live.snap);
  const st = $derived(live.status);
  const build = $derived(st?.soloist);
  const daysLeft = $derived(build ? Math.ceil((Date.parse(build.expires_at) - live.now) / DAY) : 0);
  const health = $derived(
    daysLeft <= 0 ? "expired" : daysLeft <= 3 ? "danger" : daysLeft <= 14 ? "warn" : "ok",
  );
  const certDays = $derived(
    st?.cert ? Math.ceil((Date.parse(st.cert.expires_at) - live.now) / DAY) : Infinity,
  );
  const yes = (b: boolean | undefined) => (b ? "Yes" : "No");

  function stopHere() {
    if (
      confirm(
        `Stop playing on ${snap?.device_name || "this device"}? Any Spotify app can select it again.`,
      )
    ) {
      void send(["deactivate"]);
    }
  }
</script>

<h1 class="view-title">Device</h1>

<div class="grid">
  <section class="card">
    <h2>{snap?.device_name || "Soloist"}</h2>
    <dl>
      <dt>Connected to the hub</dt>
      <dd>{yes(snap?.connected)}</dd>
      <dt>Logged in to Spotify</dt>
      <dd>{yes(snap?.logged_in)}</dd>
      <dt>Active device</dt>
      <dd>{yes(snap?.is_active)}</dd>
      {#if st?.upstream}
        <dt>Connections since start</dt>
        <dd>{st.upstream.connects}</dd>
        <dt>Events received</dt>
        <dd>{st.upstream.events}</dd>
        <dt>Unknown or unreadable</dt>
        <dd>{st.upstream.unknown + st.upstream.invalid}</dd>
      {/if}
    </dl>
    <!-- deactivate needs admin: this computer, or a device with a client certificate -->
    {#if st?.you.admin}
      <button class="stop" disabled={!snap?.is_active} onclick={stopHere}>Stop playing here</button>
    {/if}
  </section>

  <section class="card">
    <h2>Soloist build</h2>
    {#if build}
      <div class="build">
        <svg
          viewBox="0 0 100 100"
          class={health}
          role="img"
          aria-label={`${Math.max(daysLeft, 0)} days left`}
        >
          <circle class="track" cx="50" cy="50" r="40" />
          <circle
            class="left"
            cx="50"
            cy="50"
            r="40"
            stroke-dasharray={`${(Math.min(Math.max(daysLeft, 0), 90) / 90) * RING} ${RING}`}
            transform="rotate(-90 50 50)"
          />
          <text x="50" y="56">{Math.max(daysLeft, 0)}</text>
          <text x="50" y="72" class="small">days left</text>
        </svg>
        <dl>
          <dt>Version</dt>
          <dd>{build.version}</dd>
          <dt>Built</dt>
          <dd>{dateOnly(new Date(build.built_at))}</dd>
          <dt>Expires</dt>
          <dd>{dateOnly(new Date(build.expires_at))}</dd>
        </dl>
      </div>
    {:else}
      <p class="muted">
        Unknown: the hub reads it from <code>soloist-hashes.log</code>, written when a release is
        installed.
      </p>
    {/if}
  </section>

  <section class="card">
    <h2>Hub</h2>
    <dl>
      <dt>Version</dt>
      <dd>{st?.hub.version || "dev"}</dd>
      <dt>Running for</dt>
      <dd>{st ? since(new Date(st.hub.started_at), live.now) : "–"}</dd>
      <dt>Event stream</dt>
      <dd>{live.stream === "live" ? "Live" : "Reconnecting"}</dd>
      <dt>Events dropped</dt>
      <dd>{st?.events_dropped ?? "–"}</dd>
      <dt>Certificate until</dt>
      <dd class:soon={certDays <= 30}>{st?.cert ? dateOnly(new Date(st.cert.expires_at)) : "–"}</dd>
    </dl>
    {#if certDays <= 30}
      <p class="soon">
        {certDays > 0 ? `${certDays} days left.` : "Expired."} On the hub's computer run
        <code>soloist-hub cert init -host &lt;LAN IP&gt;</code> and restart the hub; phones keep the same
        CA.
      </p>
    {/if}
  </section>
</div>

<details class="card raw">
  <summary>Raw state</summary>
  <pre>{JSON.stringify(snap, null, 2)}</pre>
</details>

<style>
  .soon {
    color: var(--warn);
  }
  .grid {
    display: grid;
    grid-template-columns: repeat(auto-fit, minmax(260px, 1fr));
    gap: 12px;
  }
  dl {
    display: grid;
    grid-template-columns: 1fr auto;
    gap: 6px 12px;
    margin: 0;
    font-size: 14px;
  }
  dt {
    color: var(--fg-1);
  }
  dd {
    margin: 0;
    font-weight: 600;
    text-align: right;
    font-variant-numeric: tabular-nums;
  }
  .stop {
    width: 100%;
    min-height: 44px;
    margin-top: 16px;
    border: 0;
    border-radius: 999px;
    background: var(--bg-3);
    color: var(--fg-0);
    font-weight: 600;
    cursor: pointer;
  }
  .stop:disabled {
    opacity: 0.5;
    cursor: default;
  }
  .build {
    display: grid;
    grid-template-columns: 96px 1fr;
    align-items: center;
    gap: 16px;
  }
  circle {
    fill: none;
    stroke-width: 8;
  }
  .track {
    stroke: var(--bg-3);
  }
  .left {
    stroke: var(--accent);
    stroke-linecap: round;
  }
  .warn .left {
    stroke: var(--warn);
  }
  .danger .left,
  .expired .left {
    stroke: var(--danger);
  }
  text {
    fill: var(--fg-0);
    font-size: 24px;
    font-weight: 700;
    text-anchor: middle;
  }
  text.small {
    fill: var(--fg-1);
    font-size: 9px;
    font-weight: 400;
  }
  .raw {
    margin-top: 12px;
  }
  pre {
    max-height: 400px;
    overflow: auto;
    font-family: var(--mono);
    font-size: 12px;
  }
  code {
    font-family: var(--mono);
  }
</style>
