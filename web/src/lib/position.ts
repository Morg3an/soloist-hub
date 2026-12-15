import type { Position } from "./types";

// Same rule as upstream.Position.At: position_ms + (now − timestamp_ms) × speed.
export function positionAt(p: Position, nowMs: number): number {
  if (p.speed <= 0 || p.timestamp_ms <= 0) return p.position_ms;
  return p.position_ms + Math.max(nowMs - p.timestamp_ms, 0) * p.speed;
}

// 0:05, 3:07, 1:02:03
export function clock(ms: number): string {
  const s = Math.max(Math.floor(ms / 1000), 0);
  const mm = Math.floor((s % 3600) / 60);
  const ss = String(s % 60).padStart(2, "0");
  return s >= 3600 ? `${Math.floor(s / 3600)}:${String(mm).padStart(2, "0")}:${ss}` : `${mm}:${ss}`;
}
