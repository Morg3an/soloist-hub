import { ApiError, command, explain } from "./api";
import { can, clampVolume, nextRepeat, repeatSteps } from "./controls";
import { live, maxVolume, refresh } from "./live.svelte";
import { positionAt } from "./position";

// Playback actions shared by the Stage, the player bar and the keyboard.
export const player = $state({
  busy: false, // a transport command is waiting for the hub's confirmation
  error: "",
  volDraft: null as number | null, // while the volume slider moves
  seekDraft: null as number | null, // while a position slider is held
});

export const playing = () => live.snap?.status === "playing";
export const ready = () => !!live.snap?.connected && !!live.snap.logged_in;
export const hasTrack = () => ready() && !!live.snap?.item?.uri;
export const duration = () => live.snap?.item?.decorations.playback.duration_ms ?? 0;
export const position = () =>
  live.snap ? Math.min(positionAt(live.snap.position, live.now), duration()) : 0;
export const volume = () => player.volDraft ?? live.snap?.volume ?? 0;
export const repeat = () => live.snap?.options?.repeat ?? "off";
export const shuffle = () => !!live.snap?.options?.shuffle;

type Step = [string, Record<string, unknown>?];

// Runs commands one after another; transport controls wait until the hub has confirmed.
export async function send(...steps: Step[]): Promise<void> {
  player.busy = true;
  player.error = "";
  try {
    for (const [name, args] of steps) await command(name, args);
  } catch (e) {
    player.error = explain(e);
    if (e instanceof ApiError && e.status === 401) await refresh();
  } finally {
    player.busy = false;
  }
}

export const togglePlay = () => send([playing() ? "pause" : "play"]);
export const toggleShuffle = () => send(["set_shuffle", { enabled: !shuffle() }]);
export const cycleRepeat = () =>
  send(...repeatSteps(repeat(), nextRepeat(repeat())).map(([n, on]): Step => [n, { enabled: on }]));
export const seekTo = (ms: number) =>
  send(["seek", { position_ms: Math.round(Math.min(Math.max(ms, 0), duration())) }]);

let volTimer: ReturnType<typeof setTimeout> | undefined;

// Volume follows the slider, sent at most every 150 ms, within the hub's rules.
export function setVolume(want: number): void {
  const step = live.status?.settings.volume_step ?? 20;
  const v = clampVolume(want, live.snap?.volume ?? 0, maxVolume(), step);
  player.volDraft = v;
  player.error = want > v && v < maxVolume() ? `Volume rises at most ${step} at a time.` : "";
  clearTimeout(volTimer);
  volTimer = setTimeout(async () => {
    try {
      await command("set_volume", { volume: v });
    } catch (e) {
      player.error = explain(e);
    }
    await refresh();
    player.volDraft = null;
  }, 150);
}

// Keyboard (docs/ui.md §6), on every view. Inputs, buttons, links and fold-outs keep their own keys.
export function onKey(e: KeyboardEvent): void {
  const t = e.target as HTMLElement;
  if (
    e.ctrlKey ||
    e.metaKey ||
    e.altKey ||
    t.closest("input, textarea, select, button, a, summary, dialog")
  )
    return;
  if (!ready() || player.busy) return;
  const snap = live.snap;
  const step = snap?.available_actions?.seek_forward?.step_ms ?? 15_000;
  const key = e.key.length === 1 ? e.key.toLowerCase() : e.key;
  const keys: Record<string, [string | null, () => unknown]> = {
    " ": [null, togglePlay],
    ArrowLeft: e.shiftKey
      ? ["skip_prev", () => send(["skip_prev"])]
      : ["seek", () => seekTo(position() - step)],
    ArrowRight: e.shiftKey
      ? ["skip_next", () => send(["skip_next"])]
      : ["seek", () => seekTo(position() + step)],
    ArrowUp: [null, () => setVolume(volume() + 5)],
    ArrowDown: [null, () => setVolume(volume() - 5)],
    s: ["shuffle", toggleShuffle],
    r: ["set_repeat", cycleRepeat],
  };
  const k = keys[key];
  if (!k) return;
  e.preventDefault();
  const volumeKey = key === "ArrowUp" || key === "ArrowDown";
  if ((hasTrack() || volumeKey) && (k[0] === null || can(snap, k[0]))) k[1]();
}
