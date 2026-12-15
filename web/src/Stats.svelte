<script lang="ts">
  import { explain, get } from "./lib/api";
  import { pickCover, type Image } from "./lib/cover";
  import { hoursMinutes, percent } from "./lib/format";
  import OpenInSpotify from "./ui/OpenInSpotify.svelte";

  interface Overview {
    listened_ms: number;
    plays: number;
    skipped: number;
    sources: Record<string, number>;
    daily: { date: string; listened_ms: number }[];
    heatmap: number[][]; // [weekday Monday-first][hour] listened ms
  }
  interface Top {
    uri: string;
    name: string;
    artists?: string;
    plays: number;
    cover: Image[] | null;
  }

  const RANGES = [
    [7, "Week"],
    [30, "Month"],
    [365, "Year"],
  ] as const;
  const SOURCES: Record<string, string> = {
    context: "Playlists & albums",
    queue: "Your queue",
    autoplay: "Autoplay",
  };
  const WEEKDAYS = ["Mon", "Tue", "Wed", "Thu", "Fri", "Sat", "Sun"];

  let days = $state(30);
  let data = $state<{ o: Overview; tracks: Top[]; artists: Top[] } | null>(null);
  let error = $state("");

  $effect(() => {
    const d = days;
    let current = true;
    Promise.all([
      get<Overview>(`/stats/overview?days=${d}`),
      get<Top[]>(`/stats/top-tracks?days=${d}&limit=12`),
      get<Top[]>(`/stats/top-artists?days=${d}&limit=10`),
    ]).then(
      ([o, tracks, artists]) => current && ((data = { o, tracks, artists }), (error = "")),
      (e) => current && (error = explain(e)),
    );
    return () => (current = false);
  });

  const o = $derived(data?.o);
  const max = $derived(Math.max(1, ...(o?.daily.map((d) => d.listened_ms) ?? [])));
  const busiest = $derived(o?.daily.reduce((a, b) => (b.listened_ms > a.listened_ms ? b : a)));
  const heatMax = $derived(Math.max(1, ...(o?.heatmap.flat() ?? [])));
  const topSource = $derived(Object.entries(o?.sources ?? {}).sort((a, b) => b[1] - a[1])[0]?.[0]);
  const level = (ms: number) => (ms === 0 ? 0 : Math.ceil((4 * ms) / heatMax));
  const day = (iso: string) =>
    new Date(`${iso}T12:00:00`).toLocaleDateString(undefined, { day: "numeric", month: "short" });
</script>

<div class="head">
  <h1 class="view-title">Stats</h1>
  <div class="range" role="group" aria-label="Range">
    {#each RANGES as [d, label] (d)}
      <button class:on={days === d} aria-pressed={days === d} onclick={() => (days = d)}>
        {label}
      </button>
    {/each}
  </div>
</div>

{#if error}
  <p class="muted" role="alert">{error}</p>
{:else if !o || !data}
  <p class="muted">Loading…</p>
{:else}
  <div class="tiles">
    <div class="card"><span>Listened</span><b>{hoursMinutes(o.listened_ms)}</b></div>
    <div class="card"><span>Plays</span><b>{o.plays}</b></div>
    <div class="card"><span>Skipped</span><b>{percent(o.skipped, o.plays + o.skipped)}</b></div>
    <div class="card">
      <span>Mostly from</span><b class="word">
        {topSource === undefined ? "–" : (SOURCES[topSource] ?? "Unknown")}
      </b>
    </div>
  </div>

  <div class="charts">
    <section class="card">
      <h2>
        Listening per day
        {#if busiest?.listened_ms}<small>
            {day(busiest.date)}: {hoursMinutes(busiest.listened_ms)} (most)
          </small>{/if}
      </h2>
      <svg
        viewBox={`0 0 ${o.daily.length} 100`}
        preserveAspectRatio="none"
        role="img"
        aria-label="Minutes listened per day; the table below has the numbers"
      >
        {#each o.daily as d, i (d.date)}
          {@const h = (d.listened_ms / max) * 100}
          <rect x={i + 0.15} width="0.7" y={100 - h} height={h}>
            <title>{day(d.date)}: {hoursMinutes(d.listened_ms)}</title>
          </rect>
        {/each}
      </svg>
      <p class="axis">
        <span>{day(o.daily[0].date)}</span><span>{day(o.daily[o.daily.length - 1].date)}</span>
      </p>
      <details>
        <summary>Show as a table</summary>
        <table>
          <thead><tr><th scope="col">Day</th><th scope="col">Listened</th></tr></thead>
          <tbody>
            {#each o.daily.filter((d) => d.listened_ms > 0) as d (d.date)}
              <tr><td>{day(d.date)}</td><td>{hoursMinutes(d.listened_ms)}</td></tr>
            {:else}
              <tr><td colspan="2">Nothing yet.</td></tr>
            {/each}
          </tbody>
        </table>
      </details>
    </section>

    <section class="card">
      <h2>
        When you listen <small class="legend">
          less <i class="l1"></i><i class="l2"></i><i class="l3"></i><i class="l4"></i> more
        </small>
      </h2>
      <div class="heat" role="img" aria-label="Listening by weekday and hour">
        <span></span>
        {#each Array.from({ length: 24 }, (_, h) => h) as h (h)}<span class="hour">
            {h % 6 === 0 ? String(h).padStart(2, "0") : ""}
          </span>{/each}
        {#each o.heatmap as row, w (w)}
          <span class="wd">{WEEKDAYS[w]}</span>
          {#each row as ms, h (h)}
            <i
              class={`l${level(ms)}`}
              title={`${WEEKDAYS[w]} ${String(h).padStart(2, "0")}:00 · ${hoursMinutes(ms)}`}
            ></i>
          {/each}
        {/each}
      </div>
    </section>
  </div>

  <h2 class="shelf-title">Top tracks</h2>
  {#if data.tracks.length}
    <ul class="shelf">
      {#each data.tracks as t, i (i)}
        {@const src = pickCover(t.cover, "large")}
        <li>
          <div class="art">
            {#if src}<img {src} alt="" loading="lazy" />{/if}
          </div>
          <b>{t.name}</b>
          <span>{t.artists}</span>
          <span class="plays">
            {t.plays}
            {t.plays === 1 ? "play" : "plays"}
            <OpenInSpotify uri={t.uri} />
          </span>
        </li>
      {/each}
    </ul>
  {:else}
    <p class="muted">No plays in this range yet.</p>
  {/if}

  <h2 class="shelf-title">Top artists</h2>
  <ol class="artists">
    {#each data.artists as a, i (i)}
      <li>
        <b>{a.name}</b> <span>{a.plays} {a.plays === 1 ? "play" : "plays"}</span>
        <OpenInSpotify uri={a.uri} />
      </li>
    {:else}
      <li class="muted">No plays in this range yet.</li>
    {/each}
  </ol>
{/if}

<style>
  .head {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    justify-content: space-between;
    gap: 8px;
  }
  .range {
    display: flex;
    gap: 4px;
    margin-bottom: 16px;
    padding: 4px;
    border-radius: 999px;
    background: var(--bg-2);
  }
  .range button {
    min-height: 36px;
    padding: 0 14px;
    border: 0;
    border-radius: 999px;
    background: transparent;
    color: var(--fg-1);
    cursor: pointer;
  }
  .range button.on {
    background: var(--fg-0);
    color: var(--bg-0);
    font-weight: 600;
  }
  .tiles {
    display: grid;
    grid-template-columns: repeat(auto-fit, minmax(150px, 1fr));
    gap: 12px;
  }
  .tiles span {
    display: block;
    color: var(--fg-1);
    font-size: 13px;
  }
  .tiles b {
    font-size: 24px;
  }
  .tiles .word {
    font-size: 18px;
  }
  .charts {
    display: grid;
    grid-template-columns: minmax(0, 1fr);
    gap: 12px;
    margin-top: 12px;
  }
  @media (min-width: 1100px) {
    .charts {
      grid-template-columns: minmax(0, 1fr) minmax(0, 1fr);
    }
  }
  h2 small {
    float: right;
    color: var(--fg-1);
    font-size: 12px;
    font-weight: 400;
  }
  svg {
    display: block;
    width: 100%;
    height: 140px;
  }
  rect {
    fill: var(--spotlight);
  }
  .axis {
    display: flex;
    justify-content: space-between;
    margin: 4px 0 8px;
    color: var(--fg-2);
    font-size: 12px;
  }
  table {
    width: 100%;
    margin-top: 8px;
    font-size: 13px;
    border-collapse: collapse;
  }
  th,
  td {
    padding: 4px 0;
    text-align: left;
  }
  .heat {
    display: grid;
    grid-template-columns: 28px repeat(24, minmax(0, 1fr));
    gap: 3px;
    font-size: 11px;
    color: var(--fg-2);
  }
  .heat .hour {
    font-size: 10px;
  }
  .heat i,
  .legend i {
    display: inline-block;
    aspect-ratio: 1;
    border-radius: 3px;
    background: var(--bg-3);
  }
  .legend i {
    width: 10px;
    vertical-align: middle;
  }
  .heat .l1,
  .legend .l1 {
    background: rgb(245 196 81 / 30%);
  }
  .heat .l2,
  .legend .l2 {
    background: rgb(245 196 81 / 55%);
  }
  .heat .l3,
  .legend .l3 {
    background: rgb(245 196 81 / 80%);
  }
  .heat .l4,
  .legend .l4 {
    background: var(--spotlight);
  }
  .shelf-title {
    margin: 28px 0 12px;
    font-size: 20px;
  }
  .shelf {
    display: grid;
    grid-auto-flow: column;
    grid-auto-columns: 150px;
    gap: 16px;
    margin: 0;
    padding: 0 0 8px;
    overflow-x: auto;
    list-style: none;
  }
  .shelf li {
    display: grid;
    gap: 2px;
    min-width: 0;
  }
  .art {
    aspect-ratio: 1;
    margin-bottom: 6px;
    border-radius: var(--radius-card);
    background: var(--bg-2);
    overflow: hidden;
  }
  .art img {
    display: block;
    width: 100%;
    height: 100%;
  }
  .shelf b,
  .shelf span {
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }
  .shelf b {
    font-size: 14px;
  }
  .shelf span {
    color: var(--fg-1);
    font-size: 12px;
  }
  .plays {
    display: flex;
    align-items: center;
    justify-content: space-between;
  }
  .artists {
    display: grid;
    gap: 4px;
    margin: 0;
    padding-left: 24px;
  }
  .artists li span {
    color: var(--fg-1);
    font-size: 13px;
  }
</style>
