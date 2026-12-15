<script lang="ts">
  import { explain, signIn } from "./lib/api";
  import { refresh, start } from "./lib/live.svelte";

  // A QR code from the Access page opens /#/pair/XXXX-XXXX: take the code, then drop it from
  // the address bar (the fragment never reaches the server; the code works once).
  const linked = /^#\/pair\/([0-9A-Za-z]{4}-[0-9A-Za-z]{4})$/.exec(location.hash)?.[1];
  if (linked) history.replaceState(null, "", location.pathname);
  let secret = $state(linked ?? "");
  let name = $state("");
  let error = $state("");
  let busy = $state(false);

  async function submit(e: SubmitEvent) {
    e.preventDefault();
    busy = true;
    error = "";
    try {
      await signIn(secret.trim(), name.trim());
      secret = "";
      await refresh();
      start();
    } catch (err) {
      error = explain(err);
      if (error.startsWith("Your sign-in")) error = "That code is wrong or has expired.";
    } finally {
      busy = false;
    }
  }
</script>

<main>
  <form onsubmit={submit}>
    <h1>Pair this browser</h1>
    <p>
      On the hub's computer, run <code>soloist-hub pair -scopes read,control,volume</code> and enter the
      code here.
    </p>
    <label>
      Pairing code
      <input bind:value={secret} required autocomplete="one-time-code" spellcheck="false" />
    </label>
    <label>
      Name for this browser <span>(optional, shown in <code>token list</code>)</span>
      <input bind:value={name} maxlength="64" placeholder="laptop firefox" />
    </label>
    <button disabled={busy || !secret.trim()}>Pair</button>
    <p class="error" role="alert">{error}</p>
  </form>
</main>

<style>
  main {
    display: grid;
    place-items: center;
    min-height: 100dvh;
    padding: 16px;
  }
  form {
    display: grid;
    gap: 16px;
    width: min(400px, 100%);
    padding: 24px;
    background: var(--bg-1);
    border-radius: var(--radius-card);
  }
  h1 {
    margin: 0;
    font-size: 24px;
  }
  p {
    margin: 0;
    color: var(--fg-1);
    font-size: 14px;
  }
  label {
    display: grid;
    gap: 6px;
    font-size: 14px;
  }
  label span {
    color: var(--fg-1);
  }
  input {
    min-height: 44px;
    padding: 0 12px;
    background: var(--bg-3);
    border: 1px solid transparent;
    border-radius: var(--radius-input);
  }
  code {
    font-family: var(--mono);
    font-size: 13px;
  }
  button {
    min-height: 44px;
    border: 0;
    border-radius: 999px;
    background: var(--accent);
    color: var(--bg-0);
    font-weight: 700;
    cursor: pointer;
  }
  button:disabled {
    opacity: 0.5;
    cursor: default;
  }
  .error {
    color: var(--danger);
    min-height: 1.4em;
  }
</style>
