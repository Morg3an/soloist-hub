<script lang="ts">
  import { del, explain, get, post } from "./lib/api";
  import { dateOnly, dateTime } from "./lib/format";
  import { live } from "./lib/live.svelte";
  import { clock } from "./lib/position";
  import Qr from "./ui/Qr.svelte";

  interface Key {
    id: number;
    name: string;
    scopes: string[];
    created_at: string;
    last_used_at: string | null;
    expires_at: string | null;
    revoked_at: string | null;
  }
  interface Session {
    id: number;
    token_id: number;
    name: string;
    ua: string;
    ip: string;
    last_seen_at: string;
    current: boolean;
  }
  interface Entry {
    at: string;
    actor: string;
    action: string;
    target: string;
    result: string;
    ip: string;
  }

  // Plain words for each scope (security.md §3).
  const SCOPES = [
    ["read", "See what's playing, the queue, history and stats"],
    ["control", "Play, pause, skip, seek, shuffle, repeat and add to the queue"],
    ["volume", "Change the volume, up to the ceiling"],
    ["search", "Search Spotify with the hub's connected account"],
    [
      "admin",
      "Manage access and stop the speaker (on this computer, or a device with a client certificate)",
    ],
  ] as const;

  let kind = $state<"pair" | "token">("pair");
  let picked = $state<Record<string, boolean>>({
    read: true,
    control: true,
    volume: true,
    search: true,
  });
  let name = $state("");
  let days = $state(0);
  let busy = $state(false);
  let error = $state("");
  // Shown once; cleared by "I've copied it" or when a new one is made.
  let made = $state<
    | { kind: "pair"; code: string; urls: string[]; expires: number }
    | { kind: "token"; secret: string }
    | null
  >(null);

  let keys = $state<Key[]>([]);
  let sessions = $state<Session[]>([]);
  let audit = $state<Entry[]>([]);
  let filter = $state("");
  let changesOnly = $state(true); // most entries are dashboard page loads

  async function load() {
    try {
      [keys, sessions, audit] = await Promise.all([
        get<Key[]>("/admin/tokens"),
        get<Session[]>("/admin/sessions"),
        get<Entry[]>(`/admin/audit?limit=200&changes=${changesOnly ? 1 : 0}`),
      ]);
    } catch (e) {
      error = explain(e);
    }
  }
  $effect(() => void load()); // also reruns when changesOnly changes (load reads it)

  const scopes = $derived(
    SCOPES.map(([s]) => s)
      .filter((s) => picked[s])
      .join(","),
  );
  const left = $derived(made?.kind === "pair" ? made.expires - live.now : 0);
  const mine = $derived(sessions.find((s) => s.current)?.token_id);
  const shown = $derived(
    audit.filter((a) =>
      `${a.actor} ${a.action} ${a.target} ${a.result} ${a.ip}`
        .toLowerCase()
        .includes(filter.trim().toLowerCase()),
    ),
  );

  async function create(e: SubmitEvent) {
    e.preventDefault();
    busy = true;
    error = "";
    made = null;
    try {
      if (kind === "pair") {
        const r = await post<{ code: string; urls: string[]; expires_at: string }>(
          "/admin/pairing-codes",
          { scopes },
        );
        made = { kind, code: r.code, urls: r.urls, expires: Date.parse(r.expires_at) };
      } else {
        const r = await post<{ token: string }>("/admin/tokens", {
          name: name.trim(),
          scopes,
          expires_days: days,
        });
        made = { kind, secret: r.token };
        name = "";
      }
      await load();
    } catch (err) {
      error = explain(err);
    } finally {
      busy = false;
    }
  }

  async function revoke(k: Key) {
    const warn = k.id === mine ? " This browser signed in with it and will be signed out." : "";
    if (!confirm(`Revoke "${k.name}"? Everything using it stops working at once.${warn}`)) return;
    try {
      await del(`/admin/tokens/${k.id}`);
      await load();
    } catch (e) {
      error = explain(e);
    }
  }

  const status = (k: Key) =>
    k.revoked_at
      ? "Revoked"
      : k.expires_at && Date.parse(k.expires_at) < live.now
        ? "Expired"
        : "Active";
  const day = (t: string | null) => (t ? dateOnly(new Date(t)) : "–");
</script>

<h1 class="view-title">Access</h1>
{#if error}<p class="error" role="alert">{error}</p>{/if}

<section class="card">
  <h2>Let something in</h2>
  <form onsubmit={create}>
    <fieldset class="kind">
      <legend>What is it?</legend>
      <label>
        <input type="radio" bind:group={kind} value="pair" /> A browser or phone (pairing code, 5 minutes)
      </label>
      <label>
        <input type="radio" bind:group={kind} value="token" /> A script or app (access key)
      </label>
    </fieldset>
    <fieldset>
      <legend>What may it do?</legend>
      {#each SCOPES as [s, text] (s)}
        <label>
          <input type="checkbox" bind:checked={picked[s]} /> <b>{s}</b>
          <span class="muted">{text}</span>
        </label>
      {/each}
    </fieldset>
    {#if kind === "token"}
      <div class="row">
        <label>
          Name <input bind:value={name} required maxlength="64" placeholder="kitchen script" />
        </label>
        <label>
          Expires
          <select bind:value={days}>
            <option value={0}>Never</option>
            <option value={30}>In 30 days</option>
            <option value={90}>In 90 days</option>
            <option value={365}>In a year</option>
          </select>
        </label>
      </div>
    {/if}
    <button class="primary" disabled={busy || !scopes || (kind === "token" && !name.trim())}>
      {kind === "pair" ? "Make a pairing code" : "Make an access key"}
    </button>
  </form>

  {#if made?.kind === "pair"}
    <div class="made" aria-live="polite">
      {#if left > 0}
        {#if made.urls[0]}<Qr
            text={made.urls[0]}
            label="QR code that opens the hub with this pairing code"
          />{/if}
        <div>
          <p class="secret">{made.code}</p>
          <p class="muted">
            Enter it on the pairing screen{made.urls[0]
              ? ", or scan the code with the phone's camera"
              : ""}. Works once, for {clock(left)} more.
          </p>
          <!-- The QR holds the first; if the phone can't reach that name, open another by hand. -->
          {#each made.urls as u (u)}<p class="url">{u}</p>{/each}
        </div>
      {:else}
        <p class="muted">That code has expired. Make a new one.</p>
      {/if}
    </div>
  {:else if made?.kind === "token"}
    <div class="made" aria-live="polite">
      <Qr text={made.secret} label="QR code of the access key" />
      <div>
        <p class="secret">{made.secret}</p>
        <p class="muted">Shown once. Store it where the script or app keeps secrets.</p>
        <div class="row">
          <button
            onclick={() =>
              navigator.clipboard
                .writeText(made?.kind === "token" ? made.secret : "")
                .catch(() => (error = "Couldn't copy. Select the key and copy it by hand."))}
          >
            Copy
          </button>
          <button class="primary" onclick={() => (made = null)}>I've copied it</button>
        </div>
      </div>
    </div>
  {/if}
</section>

<section class="card">
  <h2>Keys</h2>
  <!-- Scrolls sideways on phones; focusable so keyboard users can scroll it too. -->
  <!-- svelte-ignore a11y_no_noninteractive_tabindex -->
  <div class="scroll" role="region" aria-label="Keys table" tabindex="0">
    <table>
      <thead>
        <tr>
          <th>Name</th><th>Can</th><th>Last used</th><th>Expires</th><th>Status</th><th>
            <span class="sr-only">Action</span>
          </th>
        </tr>
      </thead>
      <tbody>
        {#each keys as k (k.id)}
          <tr class:off={status(k) !== "Active"}>
            <td>
              {k.name}{#if k.id === mine}<em>this browser</em>{/if}
            </td>
            <td>
              {#each k.scopes as s (s)}<span class="chip">{s}</span>{/each}
            </td>
            <td>{day(k.last_used_at)}</td>
            <td>{day(k.expires_at)}</td>
            <td>{status(k)}</td>
            <td>
              {#if status(k) === "Active"}<button onclick={() => revoke(k)}>Revoke</button>{/if}
            </td>
          </tr>
        {/each}
      </tbody>
    </table>
  </div>
</section>

<section class="card">
  <h2>Signed-in browsers</h2>
  <!-- Scrolls sideways on phones; focusable so keyboard users can scroll it too. -->
  <!-- svelte-ignore a11y_no_noninteractive_tabindex -->
  <div class="scroll" role="region" aria-label="Signed-in browsers table" tabindex="0">
    <table>
      <thead><tr><th>Name</th><th>Browser</th><th>From</th><th>Last seen</th></tr></thead>
      <tbody>
        {#each sessions as s (s.id)}
          <tr>
            <td>
              {s.name}{#if s.current}<em>this browser</em>{/if}
            </td>
            <td class="ua" title={s.ua}>{s.ua}</td>
            <td class="mono">{s.ip}</td>
            <td>{dateTime(new Date(s.last_seen_at))}</td>
          </tr>
        {:else}
          <tr><td colspan="4" class="muted">None.</td></tr>
        {/each}
      </tbody>
    </table>
  </div>
  <p class="muted">To sign one out, revoke its key above (a paired browser has its own key).</p>
</section>

<section class="card">
  <h2>Audit log</h2>
  <input
    type="search"
    bind:value={filter}
    placeholder="Filter by who, what, result or address"
    aria-label="Filter the audit log"
  />
  <label class="changes">
    <input type="checkbox" bind:checked={changesOnly} /> Only changes and failures
    <span class="muted">(hides successful page loads)</span>
  </label>
  <!-- Scrolls sideways on phones; focusable so keyboard users can scroll it too. -->
  <!-- svelte-ignore a11y_no_noninteractive_tabindex -->
  <div class="scroll" role="region" aria-label="Audit log table" tabindex="0">
    <table class="mono">
      <thead>
        <tr><th>Time</th><th>Who</th><th>What</th><th>Target</th><th>Result</th><th>From</th></tr>
      </thead>
      <tbody>
        {#each shown as a, i (i)}
          <tr class:bad={+a.result >= 400}>
            <td>{dateTime(new Date(a.at))}</td>
            <td>{a.actor}</td>
            <td>{a.action}</td>
            <td>{a.target}</td>
            <td>{a.result}</td>
            <td>{a.ip}</td>
          </tr>
        {/each}
      </tbody>
    </table>
  </div>
  <p class="muted">The newest 200 matching entries; entries are kept for 90 days.</p>
</section>

<style>
  section {
    margin-bottom: 12px;
  }
  form {
    display: grid;
    gap: 16px;
  }
  fieldset {
    display: grid;
    gap: 8px;
    margin: 0;
    padding: 0;
    border: 0;
  }
  legend {
    margin-bottom: 8px;
    font-weight: 600;
  }
  label {
    display: flex;
    align-items: baseline;
    gap: 8px;
  }
  fieldset label {
    display: block;
  }
  .changes {
    margin: 8px 0;
  }
  fieldset input {
    margin: 0 6px 0 0;
  }
  .row {
    display: flex;
    flex-wrap: wrap;
    gap: 12px;
  }
  input:not([type="radio"], [type="checkbox"]),
  select {
    min-height: 44px;
    padding: 0 12px;
    border: 1px solid transparent;
    border-radius: var(--radius-input);
    background: var(--bg-3);
  }
  input[type="search"] {
    width: 100%;
    margin-bottom: 8px;
  }
  button {
    min-height: 44px;
    padding: 0 16px;
    border: 1px solid var(--bg-3);
    border-radius: 999px;
    background: transparent;
    cursor: pointer;
  }
  .primary {
    justify-self: start;
    border: 0;
    background: var(--fg-0);
    color: var(--bg-0);
    font-weight: 600;
  }
  button:disabled {
    opacity: 0.5;
    cursor: default;
  }
  .made {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    gap: 16px;
    margin-top: 16px;
    padding-top: 16px;
    border-top: 1px solid var(--bg-3);
  }
  .made > div {
    flex: 1 1 260px;
    min-width: 0;
  }
  .secret {
    margin: 0 0 8px;
    font-family: var(--mono);
    font-size: 20px;
    overflow-wrap: anywhere;
    user-select: all;
  }
  .url {
    margin: 4px 0 0;
    font-family: var(--mono);
    font-size: 12px;
    overflow-wrap: anywhere;
  }
  .scroll {
    overflow-x: auto;
  }
  table {
    width: 100%;
    font-size: 14px;
    border-collapse: collapse;
  }
  th,
  td {
    padding: 6px 12px 6px 0;
    text-align: left;
    vertical-align: top;
    white-space: nowrap;
  }
  th {
    color: var(--fg-1);
    font-weight: 400;
  }
  tr.off {
    color: var(--fg-2);
  }
  tr.bad td:nth-child(5) {
    color: var(--danger);
  }
  .ua {
    max-width: 320px;
    overflow: hidden;
    text-overflow: ellipsis;
  }
  .mono {
    font-family: var(--mono);
    font-size: 12px;
  }
  .chip {
    margin-right: 4px;
    padding: 2px 8px;
    border-radius: 999px;
    background: var(--bg-3);
    font-size: 12px;
  }
  em {
    margin-left: 8px;
    color: var(--accent);
    font-size: 12px;
    font-style: normal;
  }
  .error {
    color: var(--danger);
  }
</style>
