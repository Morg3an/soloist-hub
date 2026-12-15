import type { Repeat, Snapshot } from "./types";

export const VOLUME_STEP = 20; // the hub's per-call limit when turning it up (non-admin)

// Where a volume request can go: down freely, up by at most VOLUME_STEP, never past the ceiling.
export function clampVolume(want: number, current: number, ceiling: number): number {
  const v = Math.round(Math.min(Math.max(want, 0), 100));
  return v <= current ? v : Math.min(v, current + VOLUME_STEP, Math.max(ceiling, current));
}

export function nextRepeat(r: Repeat): Repeat {
  return r === "off" ? "context" : r === "context" ? "track" : "off";
}

// Soloist has two repeat flags; the one being cleared must go first (AGENTS.md "Soloist
// facts"). Flags already in the wanted state are skipped: a no-op is never confirmed.
export function repeatSteps(from: Repeat, to: Repeat): [string, boolean][] {
  const steps: [string, boolean][] = [];
  if (from === "track" && to !== "track") steps.push(["set_repeat_track", false]);
  if (from === "context" && to !== "context") steps.push(["set_repeat_context", false]);
  if (from !== "context" && to === "context") steps.push(["set_repeat_context", true]);
  if (from !== "track" && to === "track") steps.push(["set_repeat_track", true]);
  return steps;
}

// Soloist lists what the current item allows; an empty or missing list allows everything.
export function can(snap: Snapshot | null, action: string): boolean {
  const a = snap?.available_actions;
  return !a || Object.keys(a).length === 0 || action in a;
}
