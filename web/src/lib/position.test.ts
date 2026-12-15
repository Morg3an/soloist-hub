import { describe, expect, it } from "vitest";
import { clock, positionAt } from "./position";

describe("positionAt", () => {
  const p = { position_ms: 10_000, timestamp_ms: 1_000, speed: 1 };
  it.each([
    ["advances with time", p, 3_000, 12_000],
    ["scales with speed", { ...p, speed: 1.5 }, 3_000, 13_000],
    ["holds while paused", { ...p, speed: 0 }, 9_000, 10_000],
    ["holds without a timestamp", { ...p, timestamp_ms: 0 }, 9_000, 10_000],
    ["never goes back on clock skew", p, 500, 10_000],
  ])("%s", (_, pos, now, want) => expect(positionAt(pos, now)).toBe(want));
});

describe("clock", () => {
  it.each([
    [0, "0:00"],
    [5_999, "0:05"],
    [187_000, "3:07"],
    [3_723_000, "1:02:03"],
    [-1, "0:00"],
  ])("%i ms → %s", (ms, want) => expect(clock(ms)).toBe(want));
});
