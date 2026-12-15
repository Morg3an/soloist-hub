import { expect, it } from "vitest";
import { hoursMinutes, percent, since } from "./format";

it.each([
  [0, "0 min"],
  [59 * 60_000, "59 min"],
  [60 * 60_000, "1 h 0 min"],
  [128 * 60_000, "2 h 8 min"],
])("hoursMinutes(%i) = %s", (ms, want) => expect(hoursMinutes(ms)).toBe(want));

it("percent", () => {
  expect(percent(1, 3)).toBe("33%");
  expect(percent(0, 0)).toBe("–");
});

it("since", () => {
  const now = Date.UTC(2026, 11, 15, 12);
  expect(since(new Date(now - 5 * 60_000), now)).toBe("5 min");
  expect(since(new Date(now - 3 * 3_600_000), now)).toBe("3 h");
  expect(since(new Date(now - 3 * 86_400_000), now)).toBe("3 days");
  expect(since(new Date(now + 60_000), now)).toBe("0 min");
});
