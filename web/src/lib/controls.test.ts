import { describe, expect, it } from "vitest";
import { can, clampVolume, nextRepeat, repeatSteps } from "./controls";
import type { Snapshot } from "./types";

describe("clampVolume", () => {
  it.each([
    ["down is free", 10, 60, 80, 10],
    ["up by at most 20", 90, 40, 80, 60],
    ["never past the ceiling", 90, 70, 80, 80],
    ["just inside the step", 60, 40, 80, 60],
    ["already above the ceiling: only down", 100, 95, 80, 95],
    ["rounds and bounds", -3.4, 10, 80, 0],
  ])("%s", (_, want, cur, ceil, got) => expect(clampVolume(want, cur, ceil, 20)).toBe(got));
});

describe("repeat", () => {
  it("cycles off → context → track → off", () => {
    expect([nextRepeat("off"), nextRepeat("context"), nextRepeat("track")]).toEqual([
      "context",
      "track",
      "off",
    ]);
  });
  it.each([
    ["off", "context", [["set_repeat_context", true]]],
    [
      "context",
      "track",
      [
        ["set_repeat_context", false],
        ["set_repeat_track", true],
      ],
    ],
    ["track", "off", [["set_repeat_track", false]]],
    [
      "track",
      "context",
      [
        ["set_repeat_track", false],
        ["set_repeat_context", true],
      ],
    ],
    ["off", "off", []],
  ] as const)("%s → %s", (from, to, want) => expect(repeatSteps(from, to)).toEqual(want));
});

describe("can", () => {
  const snap = (a: Snapshot["available_actions"]) => ({ available_actions: a }) as Snapshot;
  it("follows Soloist's list", () => {
    expect(can(snap({ skip_next: {} }), "skip_next")).toBe(true);
    expect(can(snap({ skip_next: {} }), "skip_prev")).toBe(false);
  });
  it("allows everything without a list", () => {
    expect(can(snap(null), "seek")).toBe(true);
    expect(can(snap({}), "seek")).toBe(true);
  });
});
