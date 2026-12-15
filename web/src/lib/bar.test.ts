import { expect, it } from "vitest";
import { intentText, searchText } from "./bar";

it("sends commands as typed and plays anything else", () => {
  for (const cmd of ["pause", "Next", "play", "volume 30", "volume up", "shuffle on", "repeat one"])
    expect(intentText(cmd)).toBe(cmd);
  expect(intentText("  play  album kind of blue ")).toBe("play album kind of blue");
  expect(intentText("queue so what")).toBe("queue so what");
  expect(intentText("kind of blue")).toBe("play kind of blue");
  expect(intentText("next level")).toBe("play next level"); // not the bare command
});

it("searches the name, not the command words", () => {
  expect(searchText("play album kind of blue")).toBe("kind of blue");
  expect(searchText("PLAY song so what")).toBe("so what");
  expect(searchText("queue so what")).toBe("so what");
  expect(searchText("play album")).toBe("album"); // a keyword alone is the name
  expect(searchText("lofi beats")).toBe("lofi beats");
  for (const cmd of ["pause", "volume 30", "repeat all", "play"]) expect(searchText(cmd)).toBe("");
});
