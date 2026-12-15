<script lang="ts">
  import {
    LogOut,
    ExternalLink,
    Pause,
    Play,
    Repeat,
    Repeat1,
    Shuffle,
    SkipBack,
    SkipForward,
    Volume1,
    VolumeX,
  } from "@lucide/svelte";
  import { ApiError, command, explain, signOut } from "./lib/api";
  import { can, clampVolume, nextRepeat, repeatSteps, VOLUME_STEP } from "./lib/controls";
  import { live, refresh, stop } from "./lib/live.svelte";
  import { clock, positionAt } from "./lib/position";
  import { webPlayerUrl } from "./lib/spotify";
  import type { Entity } from "./lib/types";

  let now = $state(Date.now());
  let error = $state("");
  let busy = $state(false);
  let seekDraft = $state<number | null>(null); // while the position slider is held
  let volDraft = $state<number | null>(null); // while the volume slider moves
  let volTimer: ReturnType<typeof setTimeout> | undefined;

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
  const webUrl = $derived(webPlayerUrl(item?.uri));
  const light = $derived(!snap?.connected ? "off" : playing ? "on" : "dim");
  const volume = $derived(volDraft ?? snap?.volume ?? 0);
  const repeat = $derived(snap?.options?.repeat ?? "off");
  const shuffle = $derived(!!snap?.options?.shuffle);
  const seekStep = $derived(snap?.available_actions?.seek_forward?.step_ms ?? 15_000);

  function pickCover(e?: Entity): string | undefined {
    const covers = e?.decorations.visual_identity.cover ?? [];
    const url = (covers.find((c) => c.size === "large") ?? covers[0])?.url;
    return url?.startsWith("https://i.scdn.co/") ? url : undefined;
  }

  type Step = [string, Record<string, unknown>?];

  // Runs commands one after another; the transport buttons wait until the hub has confirmed.
  async function send(...steps: Step[]) {
    busy = true;
    error = "";
    try {
      for (const [name, args] of steps) await command(name, args);
    } catch (e) {
      error = explain(e);
      if (e instanceof ApiError && e.status === 401) await refresh();
    } finally {
      busy = false;
    }
  }

  const togglePlay = () => send([playing ? "pause" : "play"]);
  const toggleShuffle = () => send(["set_shuffle", { enabled: !shuffle }]);
  const cycleRepeat = () =>
    send(...repeatSteps(repeat, nextRepeat(repeat)).map(([n, on]): Step => [n, { enabled: on }]));
  const seekTo = (ms: number) =>
    send(["seek", { position_ms: Math.round(Math.min(Math.max(ms, 0), duration)) }]);

  // Volume follows the slider, sent at most every 150 ms, within the hub's rules.
  function setVolume(want: number) {
    const v = clampVolume(want, snap?.volume ?? 0, live.maxVolume);
    volDraft = v;
    error = want > v && v < live.maxVolume ? `Volume rises at most ${VOLUME_STEP} at a time.` : "";
    clearTimeout(volTimer);
    volTimer = setTimeout(async () => {
      try {
        await command("set_volume", { volume: v });
      } catch (e) {
        error = explain(e);
      }
      await refresh();
      volDraft = null;
    }, 150);
  }

  // Keyboard (docs/ui.md §6). Inputs and buttons keep their own keys.
  function onKey(e: KeyboardEvent) {
    const t = e.target as HTMLElement;
    if (e.ctrlKey || e.metaKey || e.altKey || t.closest("input, textarea, select, button")) return;
    if (!ready || busy) return;
    const key = e.key.length === 1 ? e.key.toLowerCase() : e.key;
    const keys: Record<string, [string | null, () => unknown]> = {
      " ": [null, togglePlay],
      ArrowLeft: e.shiftKey
        ? ["skip_prev", () => send(["skip_prev"])]
        : ["seek", () => seekTo(position - seekStep)],
      ArrowRight: e.shiftKey
        ? ["skip_next", () => send(["skip_next"])]
        : ["seek", () => seekTo(position + seekStep)],
      ArrowUp: [null, () => setVolume(volume + 5)],
      ArrowDown: [null, () => setVolume(volume - 5)],
      s: ["shuffle", toggleShuffle],
      r: ["set_repeat", cycleRepeat],
    };
    const k = keys[key];
    if (!k) return;
    e.preventDefault();
    const volumeKey = key === "ArrowUp" || key === "ArrowDown";
    if ((hasTrack || volumeKey) && (k[0] === null || can(snap, k[0]))) k[1]();
  }

  async function leave() {
    await signOut().catch(() => {});
    stop();
    live.signedIn = false;
    live.snap = null;
  }
</script>

<svelte:window onkeydown={onKey} />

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
        {#if webUrl}
          <a href={webUrl} target="_blank" rel="noopener noreferrer">
            {d.identity.name}
          </a>
        {:else}{d.identity.name}{/if}
        {#if explicit}<span class="badge" title="Explicit">E</span>{/if}
      </h1>
      <p class="meta">{artists}{album ? ` · ${album}` : ""}</p>
      {#if webUrl}
        <!-- New tab, no opener and no referrer: Spotify learns nothing about the hub. -->
        <a class="open" href={webUrl} target="_blank" rel="noopener noreferrer">
          <ExternalLink size={16} /> Open in Spotify
        </a>
      {/if}
      <p class="sr-only" aria-live="polite">Now playing {d.identity.name} by {artists}</p>

      <input
        type="range"
        class="seek"
        min="0"
        max={duration || 1}
        step="1000"
        value={seekDraft ?? position}
        disabled={!can(snap, "seek") || busy}
        aria-label="Track position"
        aria-valuetext={clock(seekDraft ?? position)}
        oninput={(e) => (seekDraft = +e.currentTarget.value)}
        onchange={async (e) => {
          await seekTo(+e.currentTarget.value);
          seekDraft = null;
        }}
      />
      <p class="time"><span>{clock(seekDraft ?? position)}</span><span>{clock(duration)}</span></p>
    {:else if ready}
      <p class="empty">The stage is empty. Start something from any Spotify app.</p>
    {/if}

    <div class="controls">
      <button
        class="icon toggle"
        class:on={shuffle}
        disabled={!hasTrack || busy || !can(snap, "shuffle")}
        onclick={toggleShuffle}
        aria-label="Shuffle"
        aria-pressed={shuffle}
      >
        <Shuffle size={20} />
      </button>
      <button
        class="icon"
        disabled={!hasTrack || busy || !can(snap, "skip_prev")}
        onclick={() => send(["skip_prev"])}
        aria-label="Previous"
      >
        <SkipBack size={24} />
      </button>
      <button
        class="play"
        disabled={!ready || busy}
        onclick={togglePlay}
        aria-label={playing ? "Pause" : "Play"}
      >
        {#if playing}<Pause size={28} />{:else}<Play size={28} />{/if}
      </button>
      <button
        class="icon"
        disabled={!hasTrack || busy || !can(snap, "skip_next")}
        onclick={() => send(["skip_next"])}
        aria-label="Next"
      >
        <SkipForward size={24} />
      </button>
      <button
        class="icon toggle"
        class:on={repeat !== "off"}
        disabled={!hasTrack || busy || !can(snap, "set_repeat")}
        onclick={cycleRepeat}
        aria-label={`Repeat: ${repeat}`}
      >
        {#if repeat === "track"}<Repeat1 size={20} />{:else}<Repeat size={20} />{/if}
      </button>
    </div>

    <label class="volume">
      {#if volume === 0}<VolumeX size={20} />{:else}<Volume1 size={20} />{/if}
      <input
        type="range"
        min="0"
        max="100"
        list="ceiling"
        value={volume}
        disabled={!ready}
        aria-label="Volume"
        oninput={(e) => setVolume(+e.currentTarget.value)}
      />
      <datalist id="ceiling"><option value={live.maxVolume} label="ceiling"></option></datalist>
      <span class="vol">{volume}</span>
    </label>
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
  .open {
    display: inline-flex;
    align-items: center;
    gap: 6px;
    justify-self: start;
    min-height: 32px;
    padding: 0 12px;
    border: 1px solid var(--bg-3);
    border-radius: 999px;
    color: var(--fg-0);
    font-size: 13px;
    font-weight: 600;
    text-decoration: none;
  }
  .open:hover {
    border-color: var(--fg-1);
  }
  .meta,
  .empty {
    margin: 0;
    color: var(--fg-1);
    font-size: 14px;
  }
  input[type="range"] {
    width: 100%;
    accent-color: var(--fg-0);
    cursor: pointer;
  }
  input[type="range"]:disabled {
    cursor: default;
    opacity: 0.6;
  }
  .seek {
    margin-top: 16px;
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
  .toggle.on {
    color: var(--accent);
  }
  .volume {
    display: flex;
    align-items: center;
    gap: 12px;
    width: min(100%, 320px);
    margin: 8px auto 0;
    color: var(--fg-1);
  }
  .vol {
    min-width: 3ch;
    font-size: 12px;
    font-variant-numeric: tabular-nums;
    text-align: right;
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
