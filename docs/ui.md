# soloist-hub — UI

> Feels like Spotify at a glance — dark, cover-art-led, green for "go" — but it's a **control
> room**, not a music app. The Soloist touch: one spotlight, one performer, everything else
> in the wings.

## 1. Principles
1. **Now Playing is the stage.** Cover art and the current track dominate; everything else is secondary.
2. **Live, never stale.** Every value on screen comes from the SSE stream; show "reconnecting" rather than lying.
3. **Security is visible.** Who is connected, which token did what, how long until the Soloist build expires.
4. **Thumb-first.** Usable one-handed on a 360 px phone; desktop gets the extra panels.
5. **No brand impersonation.** Spotify-*esque* styling, but no Spotify logo/wordmark as our identity, no "Spotify" in the product name. Follow Spotify's developer design & attribution guidelines for cover art and metadata (show artwork unaltered, attribute content to Spotify, link back where required).

## 2. Visual language

### Colour tokens
| Token | Value | Use |
|---|---|---|
| `--bg-0` | `#0B0B0C` | app background ("the dark hall") |
| `--bg-1` | `#121214` | panels |
| `--bg-2` | `#1C1C1F` | cards, hover |
| `--bg-3` | `#2A2A2E` | inputs, pressed |
| `--fg-0` | `#FFFFFF` | primary text |
| `--fg-1` | `#B3B3B8` | secondary text |
| `--fg-2` | `#6E6E76` | tertiary / disabled |
| `--accent` | `#1ED760` | play, active, success (Spotify-esque green) |
| `--spotlight` | `#F5C451` | **Soloist touch**: the spotlight — focus rings, "live" indicator, highlights in stats |
| `--warn` | `#FFB020` | expiry ≤ 14 days, rate-limit |
| `--danger` | `#FF4D5E` | expired, auth failures, revoke |
| `--info` | `#5AA9FF` | links, neutral info |

Contrast: all text pairs ≥ 4.5:1 on their background; the green and spotlight are used for fills/icons with dark text on top, or as text only at ≥ 18 px bold.

### Dynamic theming
Extract the dominant colour from the current cover (small canvas sample of the `small` cover size) and paint a **top-down gradient** `cover-colour → --bg-0` behind Now Playing — the Spotify feel. Clamp lightness so text contrast never drops below 4.5:1. Respect `prefers-reduced-motion` (no colour transitions).

### The spotlight motif (Soloist identity)
- A soft radial glow (`--spotlight` at 8–12 % alpha) sits *above* the cover art, as if a stage light is on the performer.
- When playback pauses, the light dims (opacity 0.3); when Soloist is disconnected, it turns off and the cover desaturates.
- Logo idea: a single filled circle (the spot) over a thin horizontal line (the stage). Original mark — no Spotify waves.
- Empty states use the dark stage with the light off: "The stage is empty. Start something from any Spotify app."

### Typography
- **Figtree** (self-hosted via `@fontsource/figtree`, OFL) — geometric and friendly, close in spirit to Spotify's typeface without copying it.
- **JetBrains Mono** for tokens, URIs, audit log, JSON.
- Scale: 12 / 14 / 16 / 20 / 24 / 32 / 48. Track title 24–32 bold; meta 14 regular `--fg-1`.

### Shape & motion
- Radius: 8 px cards, 4 px inputs, full-round play button & avatars.
- Motion: 150–200 ms ease-out; progress bar interpolates at 60 fps via `requestAnimationFrame` from `position_sync` anchors (no polling).
- Icons: Lucide (`@lucide/svelte`), 20/24 px, 1.75 stroke.

## 3. Layout

### Desktop (≥ 1024 px) — three-zone like Spotify
```
┌──────────┬─────────────────────────────────────────┬──────────────┐
│ Sidebar  │  Main view                              │ Right panel  │
│ Stage    │                                         │ Up next      │
│ Queue    │   (Now Playing / Stats / History …)     │ (queue, 10)  │
│ Stats    │                                         │              │
│ History  │                                         │ Live events  │
│ Device   │                                         │ (mini trace) │
│ Access   │                                         │              │
│ Settings │                                         │              │
├──────────┴─────────────────────────────────────────┴──────────────┤
│ Player bar: cover · title/artist · prev/play/next · progress ·     │
│             shuffle · repeat · volume · device status              │
└────────────────────────────────────────────────────────────────────┘
```

### Mobile (< 768 px)
- Full-screen Now Playing (big cover, gradient, controls), bottom tab bar: Stage · Queue · Library · Stats · History · Device (six tabs, about 60 px each at 360 px; admin pages are desktop-only).
- Mini player pinned above tab bar on other tabs.
- Swipe up on Now Playing → Queue.

## 4. Views

### 4.1 Stage (Now Playing)
- Cover (xlarge), title, creators (links open in Spotify via `open.spotify.com/...`), album/show, explicit badge.
- Progress (interpolated), elapsed/total; seek by drag (sends `seek` on release only).
- Controls: prev, play/pause, next, shuffle, repeat (off/context/track cycle), volume slider (debounced 150 ms, capped by server ceiling — show the ceiling as a tick on the slider).
- Context chip: "Playing from *Playlist name*" / "Autoplay".
- "Open in Spotify" pill: opens the item on `open.spotify.com` in a new tab (`rel="noopener noreferrer"`). The link is built only from a validated URI (known type, 22-character base62 ID), never from free text, so it can't point anywhere else. Also on queue, history and stats rows.
- Spotlight state + "live" dot (green = connected, spotlight-amber = reconnecting, grey = down).
- `Ctrl+K` / `/` command bar (M5): "play …", "queue …", "volume 30" (§4.8).

### 4.2 Queue
- Previous (collapsed) · **Now** · Up next (up to 80, fetched with `get_queue`), each row with source tag: `context` / `queue` / `autoplay`.
- Add-to-queue via search (M5). Reorder/jump not available (Soloist limitation, upstream #37) — show a subtle tooltip instead of a dead button.

### 4.3 Stats (from the logger)
- Range switch: Week / Month / Year.
- Header tiles: Listened, Plays (counted: ≥ 30 s or ≥ 50 %), Skipped (%), Mostly from (top source). The logger has no "played to the end" flag, so the dashboard doesn't claim one.
- Top tracks / artists / albums (cover grid, Spotify-shelf style, horizontal scroll).
- Listening heatmap: day-of-week × hour (spotlight-amber scale).
- "Listening per day" bars with the busiest day called out and a "Show as a table" toggle (screen readers, exact numbers); completion vs skip bar.
- Date range picker; everything also downloadable as CSV.
- Charts: plain SVG and CSS grids styled with tokens (no chart library; no inline styles, so the CSP stays strict).

### 4.4 History
- Infinite list of plays: time, cover, title, listened/duration, badges (skipped, completed, autoplay). Filter by date, artist, skipped.

### 4.5 Device & Health
- Device name, active/inactive, logged-in state, Soloist version & build date, **expiry countdown** (ring gauge: green > 14 d, warn ≤ 14, danger ≤ 3, expired).
- Upstream status, reconnect count, last event age, WS endpoint (loopback), hub uptime.
- Playback options: shuffle, repeat, playback speed, modes (from `options`).
- Raw inspector: collapsible JSON of last `playback_state` (mono, copy button) — redacted where needed.

### 4.6 Access (admin)
- Tokens table: name, scopes (chips), last used, expiry, revoke.
- Create token wizard → shows secret once + QR code (for the phone), with "I've copied it" confirmation.
- Pairing code generator (countdown).
- Client certificates (v1.1): issue, download `.p12`, revoke.
- Audit log: time, actor, action, args, result, IP; filter; export.
- Active sessions: device/UA, IP, last seen, kill session.

### 4.7 Settings
- Volume ceiling, quiet hours, play/skip thresholds, retention, theme (dark only v1; "dim stage" high-contrast variant), Web API connect/disconnect.

### 4.8 Command bar (M5)
- Opens over any view: `/` (when not typing in a field) or `Ctrl+K` / `⌘K`; the Search item in the desktop sidebar; the search button in the phone top bar. A native modal `<dialog>`: focus stays inside, `Esc` or Close shuts it.
- Results appear 400 ms after typing stops (`/search`, at least 2 characters): Songs, Albums, Playlists, Podcast episodes, 5 each, with an E badge on explicit items. Each row: Play, Queue (songs only: Soloist queues tracks only), Open in Spotify. For "play album …" or "queue …" only the name is searched.
- Enter sends the text to `/intent`: a command as typed, anything else as `play <text>` (the best match). The reply ("Playing Blue – Artist") is announced; "Not this one?" lists the alternatives with the same buttons.
- Without the `search` scope or a connected Spotify account, typing says which, and commands still work. Nothing typed is kept in the browser.

### 4.9 Library (M5)
- The connected Spotify account's playlists (owned or followed) and saved albums, 50 of each at first, "Show more" for the next 50. Each row: Play, Open in Spotify. A filter box narrows what's loaded, without asking Spotify.
- Needs the `search` scope and a connected account; otherwise the page says which. If the account was connected before Library existed, it says to connect Spotify again in Settings.

## 5. States & feedback
| State | UI |
|---|---|
| Upstream down | Spotlight off, banner "Soloist isn't reachable — is the service running?" + `systemctl --user status soloist` copy button |
| Not logged in (Soloist) | Stage shows "Select *<device name>* in any Spotify app to wake it up" |
| Build ≤ 14 d | Persistent warn banner with link to official downloads page |
| Expired (exit 10) | Danger takeover on Health, controls disabled |
| 401 | Redirect to pairing screen |
| 403 | Toast "Your access key can't do that" (no detail leak) |
| 429 | Toast with retry-after countdown; disable control briefly |
| Command pending | Optimistic UI only for play/pause; others show spinner until confirming event arrives (≤ 3 s, then revert + toast) |

## 6. Accessibility
- Full keyboard: `Space` play/pause, `←/→` seek 10 s, `Shift+←/→` prev/next, `↑/↓` volume, `S` shuffle, `R` repeat, `/` command bar.
- ARIA live region announces track changes (politely, debounced).
- Focus ring = 2 px `--spotlight` outline (the Soloist touch doubles as a11y).
- Hit targets ≥ 44 px on touch.

## 7. Tech notes
- Svelte 5 runes for stores: `playback`, `queue`, `health`, `session`; one SSE client module feeds them.
- No external fonts/CDNs at runtime; only images from Spotify's CDNs (`https://*.scdn.co`, `https://*.spotifycdn.com`) allowed by CSP.
- Built assets fingerprinted; served with long cache + `index.html` no-cache.
- Component kit: headless (Bits UI or Melt UI) + own styles — no heavy design system.
