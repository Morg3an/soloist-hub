<script lang="ts">
  import {
    ChartColumn,
    Clock,
    KeyRound,
    Library as LibraryIcon,
    ListMusic,
    LogOut,
    Search,
    Settings as Cog,
    Speaker,
    Spotlight,
  } from "@lucide/svelte";
  import Access from "./Access.svelte";
  import Settings from "./Settings.svelte";
  import Device from "./Device.svelte";
  import History from "./History.svelte";
  import Library from "./Library.svelte";
  import { signOut } from "./lib/api";
  import { pickCover, stageTint } from "./lib/cover";
  import { live, stop } from "./lib/live.svelte";
  import { onKey, player } from "./lib/player.svelte";
  import { route } from "./lib/router.svelte";
  import Queue from "./Queue.svelte";
  import Stage from "./Stage.svelte";
  import Stats from "./Stats.svelte";
  import CommandBar from "./ui/CommandBar.svelte";
  import PlayerBar from "./ui/PlayerBar.svelte";

  let bar: { open: () => void } | undefined = $state();

  const NAV = [
    { view: "stage", label: "Stage", icon: Spotlight },
    { view: "queue", label: "Queue", icon: ListMusic },
    { view: "library", label: "Library", icon: LibraryIcon },
    { view: "stats", label: "Stats", icon: ChartColumn },
    { view: "history", label: "History", icon: Clock },
    { view: "device", label: "Device", icon: Speaker },
    { view: "access", label: "Access", icon: KeyRound, admin: true },
    { view: "settings", label: "Settings", icon: Cog, admin: true },
  ];

  // Admin pages only appear where admin works: on this computer, or with a client certificate.
  const admin = $derived(!!live.status?.you.admin);

  const DAY = 86_400_000;
  const snap = $derived(live.snap);
  const liveText = $derived(
    live.stream !== "live" ? "Reconnecting" : snap?.connected ? "Live" : "Soloist down",
  );
  const expires = $derived(live.status?.soloist?.expires_at);
  const daysLeft = $derived(expires ? Math.ceil((Date.parse(expires) - live.now) / DAY) : null);

  // One animation-frame clock for progress bars everywhere.
  $effect(() => {
    let id = requestAnimationFrame(function tick() {
      live.now = Date.now();
      id = requestAnimationFrame(tick);
    });
    return () => cancelAnimationFrame(id);
  });

  // Tint the top of the app with the cover's average colour (ui.md "Dynamic theming"). Needs
  // the CDN's CORS header to read pixels; without it the app simply stays untinted.
  const tintFrom = $derived(pickCover(snap?.item?.decorations.visual_identity.cover, "small"));
  $effect(() => {
    const root = document.documentElement;
    const src = tintFrom;
    if (!src) return void root.style.removeProperty("--tint");
    const img = new Image();
    img.crossOrigin = "anonymous";
    img.onload = () => {
      try {
        const c = document.createElement("canvas");
        c.width = c.height = 8;
        const g = c.getContext("2d", { willReadFrequently: true })!;
        g.drawImage(img, 0, 0, 8, 8);
        const px = g.getImageData(0, 0, 8, 8).data;
        const sum = [0, 0, 0];
        for (let i = 0; i < px.length; i += 4) for (let k = 0; k < 3; k++) sum[k] += px[i + k];
        const [r, gr, b] = stageTint(sum.map((v) => v / 64) as [number, number, number]);
        root.style.setProperty("--tint", `rgb(${r} ${gr} ${b})`);
      } catch {
        root.style.removeProperty("--tint");
      }
    };
    img.src = src;
    return () => (img.onload = null);
  });

  $effect(() => {
    if (!player.error) return;
    const t = setTimeout(() => (player.error = ""), 6_000);
    return () => clearTimeout(t);
  });

  async function leave() {
    await signOut().catch(() => {});
    stop();
    live.signedIn = false;
    live.snap = null;
  }
</script>

<svelte:window onkeydown={onKey} />

<header class="top">
  <span class="live" class:ok={liveText === "Live"} class:down={liveText === "Soloist down"}>
    {liveText}
  </span>
  <span class="device">{snap?.device_name ?? ""}</span>
  <button class="out" onclick={() => bar?.open()} aria-label="Search and commands">
    <Search size={20} />
  </button>
  <button class="out" onclick={leave} aria-label="Sign out"><LogOut size={20} /></button>
</header>

<nav aria-label="Views">
  <a class="brand" href="#/stage">
    <img src="/favicon.svg" alt="" width="24" height="24" />soloist-hub
  </a>
  <button class="find" onclick={() => bar?.open()}>
    <Search size={20} /><span>Search</span><kbd>/</kbd>
  </button>
  {#each NAV.filter((n) => !n.admin || admin) as n (n.view)}
    <a
      href={`#/${n.view}`}
      class:active={route.view === n.view}
      class:admin={n.admin}
      aria-current={route.view === n.view ? "page" : undefined}
    >
      <n.icon size={20} /><span>{n.label}</span>
    </a>
  {/each}
  <div class="foot">
    <span class="live" class:ok={liveText === "Live"} class:down={liveText === "Soloist down"}>
      {liveText}
    </span>
    <button class="out" onclick={leave} aria-label="Sign out"><LogOut size={18} /></button>
  </div>
</nav>

<main class:stage={route.view === "stage"}>
  {#if !snap?.connected}
    <p class="banner">
      Soloist isn't reachable. Is the service running? <code>systemctl --user status soloist</code>
    </p>
  {:else if !snap.logged_in}
    <p class="banner">
      Select <b>{snap.device_name || "this device"}</b> in any Spotify app to wake it up.
    </p>
  {/if}
  {#if daysLeft !== null && daysLeft <= 14}
    <p class="banner" class:danger={daysLeft <= 0}>
      {daysLeft <= 0
        ? "This Soloist build has expired."
        : `This Soloist build expires in ${daysLeft} days.`}
      Get a new one from
      <a
        href="https://developer.spotify.com/documentation/soloist"
        target="_blank"
        rel="noopener noreferrer"
      >
        developer.spotify.com
      </a>.
    </p>
  {/if}

  {#if route.view === "stage"}<Stage />
  {:else if route.view === "queue"}<Queue />
  {:else if route.view === "library"}<Library />
  {:else if route.view === "stats"}<Stats />
  {:else if route.view === "history"}<History />
  {:else if route.view === "device"}<Device />
  {:else if admin && route.view === "access"}<Access />
  {:else if admin}<Settings />
  {:else}<p class="muted">
      Only an admin on the hub's own computer, or on a device with a client certificate, can open
      this page.
    </p>{/if}
  {#if player.error}<p class="toast" role="alert">{player.error}</p>{/if}
</main>

{#if route.view !== "stage"}<aside class="player" aria-label="Player"><PlayerBar /></aside>{/if}

<CommandBar bind:this={bar} />

<style>
  .top {
    display: flex;
    align-items: center;
    gap: 12px;
    padding: 12px 16px 0;
    font-size: 14px;
    color: var(--fg-1);
  }
  .device {
    flex: 1;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }
  .live {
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
  .out {
    display: grid;
    place-items: center;
    width: 44px;
    height: 44px;
    border: 0;
    border-radius: 50%;
    background: transparent;
    color: var(--fg-1);
    cursor: pointer;
  }
  .out:hover {
    color: var(--fg-0);
  }

  /* Phones: bottom tab bar. */
  nav {
    position: fixed;
    inset: auto 0 0;
    z-index: 10;
    display: flex;
    justify-content: space-around;
    padding-bottom: env(safe-area-inset-bottom);
    border-top: 1px solid rgb(255 255 255 / 8%);
    background: rgb(11 11 12 / 92%);
    backdrop-filter: blur(16px);
  }
  nav a {
    display: grid;
    place-items: center;
    gap: 2px;
    min-width: 56px;
    min-height: 56px;
    color: var(--fg-1);
    font-size: 11px;
    text-decoration: none;
  }
  nav a.active {
    color: var(--fg-0);
  }
  .brand,
  .find,
  .foot,
  nav a.admin {
    display: none; /* admin pages are desktop-only: admin only counts on the hub's computer */
  }
  main {
    padding: 16px 16px 168px;
  }
  main.stage {
    padding-bottom: 88px;
  }
  .player {
    position: fixed;
    inset: auto 8px calc(64px + env(safe-area-inset-bottom));
    z-index: 9;
  }
  .banner {
    margin: 0 0 16px;
    padding: 12px 16px;
    border-radius: var(--radius-card);
    background: var(--bg-2);
    color: var(--fg-1);
    font-size: 14px;
  }
  .banner.danger {
    color: var(--danger);
  }
  .banner a {
    color: var(--info);
  }
  code {
    font-family: var(--mono);
    font-size: 13px;
  }
  .toast {
    position: fixed;
    inset: auto 16px calc(140px + env(safe-area-inset-bottom));
    z-index: 11;
    margin: 0;
    padding: 12px 16px;
    border-radius: var(--radius-card);
    background: var(--bg-3);
    color: var(--fg-0);
    font-size: 14px;
    text-align: center;
  }

  /* Desktop: sidebar. */
  @media (min-width: 768px) {
    .top {
      display: none;
    }
    nav {
      inset: 0 auto 0 0;
      width: 220px;
      flex-direction: column;
      justify-content: flex-start;
      gap: 4px;
      padding: 16px 12px;
      border-top: 0;
      border-right: 1px solid rgb(255 255 255 / 6%);
      background: rgb(11 11 12 / 60%);
    }
    nav a {
      grid-auto-flow: column;
      justify-content: start;
      gap: 12px;
      min-height: 40px;
      padding: 0 12px;
      border-radius: var(--radius-card);
      font-size: 15px;
    }
    nav a.active {
      background: rgb(255 255 255 / 8%);
    }
    nav a:hover {
      color: var(--fg-0);
    }
    .brand {
      display: grid;
      margin-bottom: 16px;
      color: var(--fg-0);
      font-weight: 700;
    }
    nav a.admin {
      display: grid;
    }
    .find {
      display: grid;
      grid-template-columns: auto 1fr auto;
      align-items: center;
      gap: 12px;
      min-height: 40px;
      margin-bottom: 8px;
      padding: 0 12px;
      border: 1px solid rgb(255 255 255 / 8%);
      border-radius: var(--radius-card);
      background: transparent;
      color: var(--fg-1);
      font-size: 15px;
      text-align: left;
      cursor: pointer;
    }
    .find:hover {
      color: var(--fg-0);
    }
    kbd {
      padding: 0 6px;
      border: 1px solid var(--bg-3);
      border-radius: 4px;
      font-family: var(--mono);
      font-size: 12px;
    }
    .foot {
      display: flex;
      align-items: center;
      justify-content: space-between;
      margin-top: auto;
      padding-left: 12px;
      color: var(--fg-1);
      font-size: 13px;
    }
    main {
      margin-left: 220px;
      padding: 24px 32px 120px;
    }
    main.stage {
      padding-bottom: 32px;
    }
    .player {
      inset: auto 16px 16px 236px;
    }
    .toast {
      inset: auto 32px 104px 252px;
    }
  }
</style>
