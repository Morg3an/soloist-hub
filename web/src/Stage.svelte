<script lang="ts">
  import { LogOut, Pause, Play, SkipBack, SkipForward } from "@lucide/svelte";
  import { ApiError, command, explain, signOut } from "./lib/api";
  import { live, refresh, stop } from "./lib/live.svelte";
  import { clock, positionAt } from "./lib/position";
  import type { Entity } from "./lib/types";

  const SPOTIFY_URI = /^spotify:(track|album|artist|playlist|episode|show):([A-Za-z0-9]+)$/;

  let now = $state(Date.now());
  let error = $state("");
  let busy = $state(false);

  // shortcut: uses this device's clock against Soloist's timestamps; a phone whose clock is
  // seconds off shows the progress that far off. Fix with a server-time offset if it shows.
  $effect(() => {
    let id = requestAnimationFrame(function tick() {
      now = Date.now();
      id = requestAnimationFrame(tick);
    });
    return () => cancelAnimationFrame(id);
  });

  const snap = $derived(live.snap);
  const item = $derived(snap?.item);
  const d = $derived(item?.decorations);
  const ready = $derived(!!snap?.connected && !!snap.logged_in);
  const hasTrack = $derived(ready && !!item?.uri);
  const playing = $derived(snap?.status === "playing");
  const duration = $derived(d?.playback.duration_ms ?? 0);
  const position = $derived(snap ? Math.min(positionAt(snap.position, now), duration) : 0);
  const cover = $derived(pickCover(item));
  const artists = $derived(d?.creators?.map((c) => c.entity.decorations.identity.name).join(", "));
  const album = $derived(d?.parent?.entity.decorations.identity.name);
  const explicit = $derived(d?.playback.content_ratings?.includes("explicit"));
  const light = $derived(!snap?.connected ? "off" : playing ? "on" : "dim");

  function pickCover(e?: Entity): string | undefined {
    const covers = e?.decorations.visual_identity.cover ?? [];
    const url = (covers.find((c) => c.size === "large") ?? covers[0])?.url;
    return url?.startsWith("https://i.scdn.co/") ? url : undefined;
  }

  function openUrl(uri?: string): string | undefined {
    const m = uri ? SPOTIFY_URI.exec(uri) : null;
    return m ? `https://open.spotify.com/${m[1]}/${m[2]}` : undefined;
  }

  async function send(name: string) {
    busy = true;
    error = "";
    try {
      await command(name);
    } catch (e) {
      error = explain(e);
      if (e instanceof ApiError && e.status === 401) await refresh();
    } finally {
      busy = false;
    }
  }

  async function leave() {
    await signOut().catch(() => {});
    stop();
    live.signedIn = false;
    live.snap = null;
  }
</script>

<main>
  <header>
    <span
      class="live"
      class:ok={live.stream === "live" && snap?.connected}
      class:down={!snap?.connected}
    >
      {live.stream === "live" ? (snap?.connected ? "Live" : "Soloist down") : "Reconnecting"}
    </span>
    {#if snap?.device_name}<span class="device">{snap.device_name}</span>{/if}
    <button class="icon" onclick={leave} aria-label="Sign out"><LogOut size={20} /></button>
  </header>

  {#if !snap?.connected}
    <p class="banner">
      Soloist isn't reachable. Is the service running? <code>systemctl --user status soloist</code>
    </p>
  {:else if !snap.logged_in}
    <p class="banner">
      Select <b>{snap.device_name || "this device"}</b> in any Spotify app to wake it up.
    </p>
  {/if}

  <section class="stage {light}">
    <div class="cover">
      {#if hasTrack && cover}
        <img src={cover} alt={album ? `Cover of ${album}` : ""} />
      {/if}
    </div>

    {#if hasTrack && d}
      <h1>
        {#if openUrl(item?.uri)}
          <a href={openUrl(item?.uri)} target="_blank" rel="noopener noreferrer">
            {d.identity.name}
          </a>
        {:else}{d.identity.name}{/if}
        {#if explicit}<span class="badge" title="Explicit">E</span>{/if}
      </h1>
      <p class="meta">{artists}{album ? ` · ${album}` : ""}</p>
      <p class="sr-only" aria-live="polite">Now playing {d.identity.name} by {artists}</p>

      <progress max={duration || 1} value={position} aria-label="Track position"></progress>
      <p class="time"><span>{clock(position)}</span><span>{clock(duration)}</span></p>
    {:else if ready}
      <p class="empty">The stage is empty. Start something from any Spotify app.</p>
    {/if}

    <div class="controls">
      <button
        class="icon"
        disabled={!ready || busy}
        onclick={() => send("skip_prev")}
        aria-label="Previous"
      >
        <SkipBack size={24} />
      </button>
      <button
        class="play"
        disabled={!ready || busy}
        onclick={() => send(playing ? "pause" : "play")}
        aria-label={playing ? "Pause" : "Play"}
      >
        {#if playing}<Pause size={28} />{:else}<Play size={28} />{/if}
      </button>
      <button
        class="icon"
        disabled={!ready || busy}
        onclick={() => send("skip_next")}
        aria-label="Next"
      >
        <SkipForward size={24} />
      </button>
    </div>
    <p class="error" role="alert">{error}</p>
  </section>

  <footer>Track data and artwork from Spotify.</footer>
</main>

<style>
  main {
    display: grid;
    grid-template-rows: auto auto 1fr auto;
    min-height: 100dvh;
    max-width: 560px;
    margin: 0 auto;
    padding: 16px;
  }
  header {
    display: flex;
    align-items: center;
    gap: 12px;
    font-size: 14px;
    color: var(--fg-1);
  }
  .device {
    flex: 1;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }
  .live::before {
    content: "";
    display: inline-block;
    width: 8px;
    height: 8px;
    margin-right: 6px;
    border-radius: 50%;
    background: var(--spotlight);
  }
  .live.ok::before {
    background: var(--accent);
  }
  .live.down::before {
    background: var(--fg-2);
  }
  .banner {
    margin: 16px 0 0;
    padding: 12px 16px;
    border-radius: var(--radius-card);
    background: var(--bg-2);
    color: var(--fg-1);
    font-size: 14px;
  }
  code {
    font-family: var(--mono);
    font-size: 13px;
  }
  .stage {
    position: relative;
    display: grid;
    align-content: center;
    gap: 8px;
    padding: 24px 0;
  }
  /* The Soloist touch: a stage light on the performer, dimmed when paused, off when down. */
  .stage::before {
    content: "";
    position: absolute;
    inset: -40px 0 auto;
    height: 70%;
    background: radial-gradient(ellipse at top, rgb(245 196 81 / 12%), transparent 70%);
    pointer-events: none;
    transition: opacity var(--ease);
  }
  .stage.dim::before {
    opacity: 0.3;
  }
  .stage.off::before {
    opacity: 0;
  }
  .cover {
    aspect-ratio: 1;
    width: min(100%, 400px);
    margin: 0 auto 16px;
    border-radius: var(--radius-card);
    background: var(--bg-2);
    overflow: hidden;
  }
  .cover img {
    display: block;
    width: 100%;
    height: 100%;
  }
  .off .cover img {
    filter: grayscale(1);
  }
  h1 {
    margin: 0;
    font-size: 24px;
    line-height: 1.2;
  }
  h1 a {
    color: inherit;
    text-decoration: none;
  }
  h1 a:hover {
    text-decoration: underline;
  }
  .badge {
    display: inline-block;
    margin-left: 8px;
    padding: 0 5px;
    border-radius: 2px;
    background: var(--fg-1);
    color: var(--bg-0);
    font-size: 11px;
    font-weight: 700;
    vertical-align: middle;
  }
  .meta,
  .empty {
    margin: 0;
    color: var(--fg-1);
    font-size: 14px;
  }
  progress {
    width: 100%;
    height: 4px;
    margin-top: 16px;
    appearance: none;
    border: 0;
    border-radius: 2px;
    background: var(--bg-3);
    color: var(--fg-0);
  }
  progress::-webkit-progress-bar {
    background: var(--bg-3);
    border-radius: 2px;
  }
  progress::-webkit-progress-value {
    background: var(--fg-0);
    border-radius: 2px;
  }
  progress::-moz-progress-bar {
    background: var(--fg-0);
    border-radius: 2px;
  }
  .time {
    display: flex;
    justify-content: space-between;
    margin: 0;
    color: var(--fg-2);
    font-size: 12px;
    font-variant-numeric: tabular-nums;
  }
  .controls {
    display: flex;
    justify-content: center;
    align-items: center;
    gap: 24px;
    margin-top: 8px;
  }
  button {
    border: 0;
    cursor: pointer;
    transition: transform var(--ease);
  }
  button:disabled {
    opacity: 0.4;
    cursor: default;
  }
  .icon {
    display: grid;
    place-items: center;
    width: 44px;
    height: 44px;
    border-radius: 50%;
    background: transparent;
    color: var(--fg-1);
  }
  .icon:hover:not(:disabled) {
    color: var(--fg-0);
  }
  .play {
    display: grid;
    place-items: center;
    width: 64px;
    height: 64px;
    border-radius: 50%;
    background: var(--accent);
    color: var(--bg-0);
  }
  .play:hover:not(:disabled) {
    transform: scale(1.05);
  }
  .error {
    min-height: 1.4em;
    margin: 0;
    color: var(--danger);
    font-size: 14px;
    text-align: center;
  }
  footer {
    color: var(--fg-2);
    font-size: 12px;
    text-align: center;
  }
  .sr-only {
    position: absolute;
    width: 1px;
    height: 1px;
    overflow: hidden;
    clip-path: inset(50%);
    white-space: nowrap;
  }
</style>
