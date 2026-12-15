// End-to-end check of the built dashboard (`make e2e`): a scratch hub against the fake Soloist,
// driven in headless Firefox over WebDriver BiDi, so no browser download is needed.
// Checks pairing, controls, every view, axe-core accessibility (the engine behind Lighthouse's
// score) at desktop and 360 px, no sideways scrolling on phones, and no console or CSP errors.
// E2E_SHOTS=<dir> also saves a screenshot of every view.
import { mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";

const root = resolve(import.meta.dir, "../..");
const tmp = mkdtempSync(join(tmpdir(), "shub-e2e-"));
const shots = process.env.E2E_SHOTS;
const hubPort = 20000 + Math.floor(Math.random() * 20000);
const ffPort = hubPort + 1;
const base = `https://127.0.0.1:${hubPort}/`;
const procs: Bun.Subprocess[] = [];
const failures: string[] = [];

function check(ok: boolean, what: string, detail = "") {
  console.log(`${ok ? "ok  " : "FAIL"} ${what}${ok || !detail ? "" : `: ${detail}`}`);
  if (!ok) failures.push(what);
}

// Starts a process and waits for a line on stdout or stderr matching re.
async function spawn(cmd: string[], re: RegExp): Promise<RegExpMatchArray> {
  const p = Bun.spawn(cmd, { cwd: root, stdout: "pipe", stderr: "pipe" });
  procs.push(p);
  let seen = "";
  const found = new Promise<RegExpMatchArray>((ok) => {
    for (const s of [p.stdout, p.stderr]) {
      void (async () => {
        for await (const chunk of s.pipeThrough(new TextDecoderStream())) {
          seen += chunk;
          const m = seen.match(re);
          if (m) ok(m);
        }
      })();
    }
  });
  const timeout = Bun.sleep(20_000).then(() => {
    throw new Error(`${cmd[0]} never printed ${re}:\n${seen}`);
  });
  return Promise.race([found, timeout]);
}

const hub = join(root, "bin/soloist-hub");
const run = (...args: string[]) => {
  const r = Bun.spawnSync([hub, ...args], { cwd: root });
  if (r.exitCode !== 0) throw new Error(`soloist-hub ${args[0]}: ${r.stderr}`);
  return r.stdout.toString();
};

try {
  const [, ws] = await spawn([join(root, "bin/fake-soloist")], /on (127\.0\.0\.1:\d+)/);
  run("cert", "init", "-dir", join(tmp, "tls"));
  // A build 80 days old: the expiry banner and the warn ring show up.
  const built = Math.floor(Date.now() / 1000) - 80 * 86_400;
  writeFileSync(join(tmp, "soloist-hashes.log"), `2026-01-01 9.9.9+${built} 0000 soloist\n`);
  const db = join(tmp, "hub.db");
  await spawn(
    [
      hub,
      "serve",
      "-ws",
      ws,
      "-db",
      db,
      "-tls-dir",
      join(tmp, "tls"),
      "-listen",
      `127.0.0.1:${hubPort}`,
    ],
    /soloist-hub serving/,
  );
  mkdirSync(join(tmp, "ff"));
  const firefox = process.env.FIREFOX ?? "firefox";
  await spawn(
    [
      firefox,
      "--headless",
      "--no-remote",
      "--profile",
      join(tmp, "ff"),
      "--remote-debugging-port",
      String(ffPort),
    ],
    /WebDriver BiDi listening/,
  );

  // WebDriver BiDi over one WebSocket.
  const sock = new WebSocket(`ws://127.0.0.1:${ffPort}/session`);
  let id = 0;
  const waiting = new Map<
    number,
    (m: { type: string; result?: unknown; message?: string }) => void
  >();
  const errors: string[] = [];
  sock.onmessage = (m) => {
    const msg = JSON.parse(String(m.data));
    if (msg.id && waiting.has(msg.id)) {
      waiting.get(msg.id)!(msg);
      waiting.delete(msg.id);
    } else if (msg.method === "log.entryAdded" && msg.params.level === "error") {
      errors.push(msg.params.text);
    }
  };
  await new Promise((ok) => (sock.onopen = ok));
  // If Firefox dies, fail every pending call instead of waiting forever.
  sock.onclose = () => waiting.forEach((f) => f({ type: "error", message: "Firefox closed" }));
  const send = <T>(method: string, params: object = {}) =>
    new Promise<{ type: string; result?: unknown; message?: string }>((ok) => {
      if (sock.readyState !== WebSocket.OPEN)
        return ok({ type: "error", message: "Firefox closed" });
      waiting.set(++id, ok);
      sock.send(JSON.stringify({ id, method, params }));
    }).then((m) => {
      if (m.type === "error") throw new Error(`${method}: ${m.message}`);
      return m.result as T;
    });

  // The scratch CA is not installed in the profile; this session alone accepts it.
  await send("session.new", { capabilities: { alwaysMatch: { acceptInsecureCerts: true } } });
  const { context } = await send<{ context: string }>("browsingContext.create", { type: "tab" });
  await send("session.subscribe", { events: ["log.entryAdded"], contexts: [context] });
  const js = async <T>(expression: string): Promise<T> => {
    const r = await send<{
      type: string;
      result?: { value?: T };
      exceptionDetails?: { text: string };
    }>("script.evaluate", {
      expression,
      target: { context },
      awaitPromise: true,
      resultOwnership: "none",
    });
    if (r.type === "exception")
      throw new Error(`${expression.slice(0, 80)}: ${r.exceptionDetails?.text}`);
    return r.result?.value as T;
  };
  const waitFor = async (expression: string, what: string, ms = 8_000) => {
    // 250 ms: some checks poll the API, and the read limit is 120/min with a burst of 20.
    for (const end = Date.now() + ms; Date.now() < end; await Bun.sleep(250)) {
      if (await js<boolean>(`!!(${expression})`)) return check(true, what);
    }
    check(false, what, `timed out waiting for ${expression}`);
  };
  const viewport = (width: number, height: number) =>
    send("browsingContext.setViewport", { context, viewport: { width, height } });
  const shot = async (name: string) => {
    if (!shots) return;
    const r = await send<{ data: string }>("browsingContext.captureScreenshot", {
      context,
      origin: "document",
    });
    await Bun.write(join(shots, `${name}.png`), Buffer.from(r.data, "base64"));
  };
  // Svelte's bind:value listens for input events.
  const type = (selector: string, value: string) =>
    js(
      `(() => { const i = document.querySelector(${JSON.stringify(selector)}); i.value = ${JSON.stringify(value)}; i.dispatchEvent(new Event("input", { bubbles: true })); })()`,
    );
  const click = (selector: string) =>
    js(`document.querySelector(${JSON.stringify(selector)}).click()`);
  const button = (text: string) =>
    js(
      `[...document.querySelectorAll("button")].find((b) => b.textContent.trim() === ${JSON.stringify(text)}).click()`,
    );
  const axe = readFileSync(join(root, "web/node_modules/axe-core/axe.min.js"), "utf8");
  const a11y = async (name: string) => {
    // Arrays come back as BiDi remote values; a JSON string doesn't.
    const found: string[] = JSON.parse(
      await js<string>(
        `axe.run(document).then((r) => JSON.stringify(r.violations.map((v) => v.id + " (" + v.nodes.length + "): " + v.nodes.slice(0, 3).map((n) => n.target).join(", "))))`,
      ),
    );
    check(found.length === 0, `${name}: no accessibility violations`, found.join("; "));
  };

  // Pairing screen
  await viewport(1280, 800);
  await send("browsingContext.navigate", { context, url: base, wait: "complete" });
  await waitFor(`document.querySelector("form input")`, "pairing screen loads");
  await js(axe); // the app has no page loads after this, so axe stays
  await a11y("pairing screen");
  const code = run("pair", "-db", db, "-scopes", "read,control,volume,admin")
    .trim()
    .split(" ")
    .pop()!;
  await type("form input", code);
  await js(`document.querySelector("form").requestSubmit()`);
  await waitFor(
    `document.querySelector("nav a[href='#/access']")`,
    "pairing signs in, admin pages offered on loopback",
  );

  // Controls: the fake acknowledges commands; the audit log shows the hub sent it.
  await waitFor(
    `document.querySelector("[aria-label=Pause]") && !document.querySelector("[aria-label=Pause]").disabled`,
    "stage shows a playing track",
  );
  await click("[aria-label=Pause]");
  await waitFor(
    `fetch("/api/v1/admin/audit?limit=5&changes=1").then((r) => r.json()).then((l) => l.some((a) => a.action === "POST /api/v1/commands" && a.target === "pause" && a.result === "202"))`,
    "pause reaches the hub and Soloist",
  );

  const views: [string, string][] = [
    ["stage", `document.querySelector("section.stage h1")`],
    ["queue", `document.querySelectorAll("ul.rows li").length >= 2`],
    ["library", `document.body.textContent.includes("No Spotify account is connected")`],
    ["stats", `document.querySelectorAll(".tiles .card").length === 4`],
    ["history", `document.body.textContent.includes("No plays yet")`],
    [
      "device",
      `document.body.textContent.includes("9.9.9") && document.body.textContent.includes("expires in")`,
    ],
    ["access", `document.querySelectorAll("table").length === 3`],
    ["settings", `document.body.textContent.includes("Volume ceiling")`],
  ];
  for (const [width, height] of [
    [1280, 800],
    [360, 780],
  ]) {
    await viewport(width, height);
    for (const [view, ready] of views) {
      await js(`location.hash = "#/${view}"`);
      await waitFor(ready, `${view} at ${width} px`);
      await a11y(`${view} at ${width} px`);
      if (width === 360) {
        const wide = await js<string>(
          `document.documentElement.scrollWidth > innerWidth ? [...document.querySelectorAll("main *")].filter((e) => e.getBoundingClientRect().right > innerWidth + 1 && !e.closest(".scroll")).slice(0, 3).map((e) => e.tagName + "." + e.className + " " + Math.round(e.getBoundingClientRect().right) + "px").join(", ") : ""`,
        );
        check(!wide, `${view} at 360 px: no sideways scrolling`, wide);
      }
      await shot(`${view}-${width}`);
      await Bun.sleep(700); // about a person's pace: views fetch data, and reads are 2/s with a burst of 20
    }
  }

  // Stats range switch
  await viewport(1280, 800);
  await js(`location.hash = "#/stats"`);
  await button("Week");
  await waitFor(
    `document.querySelector(".range [aria-pressed=true]").textContent.trim() === "Week"`,
    "stats switch to a week",
  );

  // Command bar: / and Ctrl+K open it; this scratch hub has no Spotify, so text commands
  // run and search explains how to connect.
  const key = (k: string, ctrl = false) =>
    js(
      `document.body.dispatchEvent(new KeyboardEvent("keydown", { key: ${JSON.stringify(k)}, ctrlKey: ${ctrl}, bubbles: true }))`,
    );
  const closeBar = async (what: string) => {
    await click("dialog [aria-label=Close]");
    await waitFor(`!document.querySelector("dialog[open]")`, what);
  };
  await key("/");
  await waitFor(
    `document.activeElement === document.querySelector("dialog[open] input")`,
    "/ opens the command bar, input focused",
  );
  await a11y("command bar at 1280 px");
  await type("dialog input", "lofi");
  await waitFor(
    `document.querySelector("dialog").textContent.includes("Search needs a Spotify account")`,
    "search without Spotify says how to connect it",
  );
  await type("dialog input", "pause");
  await js(`document.querySelector("dialog form").requestSubmit()`);
  await waitFor(
    `document.querySelector("dialog .status").textContent.trim() === "Paused"`,
    "a typed command runs and replies",
  );
  await waitFor(
    `fetch("/api/v1/admin/audit?limit=5&changes=1").then((r) => r.json()).then((l) => l.some((a) => a.action === "POST /api/v1/intent" && a.target === "pause" && a.result === "202"))`,
    "the typed pause reaches the hub and Soloist",
  );
  await shot("command-bar-1280");
  await closeBar("Close shuts the command bar");
  await key("k", true);
  await waitFor(`document.querySelector("dialog[open]")`, "Ctrl+K opens the command bar");
  await closeBar("and it closes again");
  await viewport(360, 780);
  await click("[aria-label='Search and commands']");
  await waitFor(`document.querySelector("dialog[open]")`, "the phone's search button opens it");
  await a11y("command bar at 360 px");
  const barRight = await js<number>(
    `document.querySelector("dialog").getBoundingClientRect().right`,
  );
  check(barRight <= 360, "command bar fits 360 px", `right edge at ${barRight}px`);
  await shot("command-bar-360");
  await closeBar("the phone can close it");
  await viewport(1280, 800);

  // Access: a pairing code, then an access key shown once.
  await js(`location.hash = "#/access"`);
  await waitFor(`document.querySelector("form button.primary")`, "access page loads");
  await button("Make a pairing code");
  await waitFor(
    `/^[0-9A-Z]{4}-[0-9A-Z]{4}$/.test(document.querySelector(".secret")?.textContent.trim() ?? "")`,
    "pairing code shown",
  );
  await click("input[value=token]");
  await type("input[placeholder='kitchen script']", "e2e script");
  await button("Make an access key");
  await waitFor(
    `document.querySelector(".secret")?.textContent.trim().startsWith("shub_") && document.querySelector("svg[aria-label^='QR']")`,
    "access key shown once with a QR code",
  );
  await a11y("access with a new key");
  await button("I've copied it");
  await waitFor(
    `!document.querySelector(".secret") && document.body.textContent.includes("e2e script")`,
    "key hidden after copying, listed under keys",
  );

  await shot("access-end");
  const real = errors.filter((e) => !e.includes("i.scdn.co")); // fixture covers point at made-up images
  check(real.length === 0, "no console or CSP errors", real.join("\n"));
} catch (e) {
  check(false, "run", String(e));
} finally {
  for (const p of procs) p.kill();
  await Promise.all(procs.map((p) => p.exited));
  rmSync(tmp, { recursive: true, force: true });
}
console.log(failures.length ? `\n${failures.length} failed` : "\nall passed");
process.exit(failures.length ? 1 : 0);
