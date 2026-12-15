import { expect, it } from "vitest";
import { pickCover, spotifyImage, stageTint } from "./cover";

const covers = [
  { url: "https://i.scdn.co/image/s", size: "small" },
  { url: "https://i.scdn.co/image/l", size: "large" },
];

it("prefers the asked size, then the first", () => {
  expect(pickCover(covers, "large")).toBe("https://i.scdn.co/image/l");
  expect(pickCover(covers, "xlarge")).toBe("https://i.scdn.co/image/s");
  expect(pickCover(null, "large")).toBeUndefined();
});

it("only loads from Spotify's image CDNs", () => {
  for (const ok of ["https://mosaic.scdn.co/640/x", "https://image-cdn-ak.spotifycdn.com/image/x"])
    expect(spotifyImage(ok)).toBe(ok);
  for (const bad of [
    "https://scdn.co.evil.example/x",
    "https://evilscdn.co/x",
    "https://i.scdn.co:444/x",
    "https://user@i.scdn.co/x",
    "not a url",
    undefined,
  ])
    expect(spotifyImage(bad)).toBeUndefined();
  expect(
    pickCover([{ url: "https://evil.example/x.png", size: "large" }], "large"),
  ).toBeUndefined();
  expect(pickCover([{ url: "http://i.scdn.co/image/x", size: "large" }], "large")).toBeUndefined();
  expect(
    pickCover([{ url: "https://i.scdn.co.evil.example/x", size: "large" }], "large"),
  ).toBeUndefined();
});

it("tints dark enough for white text", () => {
  // relative luminance of the brightest result stays ≤ 0.13: ≥ 4.5:1 against white
  for (const c of [
    [255, 255, 255],
    [250, 200, 20],
    [10, 20, 30],
  ] as const) {
    const [r, g, b] = stageTint([...c]).map((v) => {
      const s = v / 255;
      return s <= 0.03928 ? s / 12.92 : ((s + 0.055) / 1.055) ** 2.4;
    });
    const lum = 0.2126 * r + 0.7152 * g + 0.0722 * b;
    expect(1.05 / (lum + 0.05)).toBeGreaterThanOrEqual(4.5);
  }
});
