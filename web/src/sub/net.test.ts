import { afterEach, describe, expect, it, vi } from "vitest";

// net.ts reads the page's address when it loads.
const open = async (hash: string) => {
  vi.resetModules();
  vi.stubGlobal("location", { origin: "https://vpn.test", pathname: "/sub/tg", hash });
  const { hashAnchor, hashParams, initData, readHash } = await import("./net");
  expect(readHash(hash.slice(1))).toEqual({ anchor: hashAnchor, params: hashParams, initData });
  return { hashAnchor, hashParams, initData };
};

afterEach(() => vi.unstubAllGlobals());

describe("the address the page is opened at", () => {
  const data = "query_id%3Da%26user%3D%257B%257D";
  const signedIn = "query_id=a&user=%7B%7D";

  it.each([
    ["Telegram's data alone", `#tgWebAppData=${data}&tgWebAppVersion=8.0`, "", signedIn],
    ["an anchor before it", `#promocodes?tgWebAppData=${data}&tgWebAppVersion=8.0`, "promocodes", signedIn],
    ["an anchor alone", "#promocodes", "promocodes", ""],
    ["an encoded anchor", "#%D0%B0", "а", ""],
    ["a broken anchor", "#%", "", ""],
    ["nothing", "", "", ""],
  ])("signs in with %s", async (_, hash, anchor, initData) => {
    expect(await open(hash)).toMatchObject({ hashAnchor: anchor, initData });
  });

  it("keeps the other pairs", async () => {
    expect((await open("#open=happ")).hashParams.get("open")).toBe("happ");
  });

  // Telegram adds the visitor's own data to an address that holds a stranger's.
  it.each([
    "#promocodes?tgWebAppData=a&tgWebAppData=b",
    "#tgWebAppData=a&tgWebAppData=b",
    "#tgWebAppData=a?tgWebAppData=b",
    "#promocodes?x=1?tgWebAppData=a&tgWebAppData=b",
    "#promocodes?%74gWebAppData=a&tgWebAppData=b",
    "#promocodes?tgWebAppData=a&tgWebAppData=a",
    "#promocodes?tgWebAppData=&tgWebAppData=b",
  ])("does not sign in at %s", async (hash) => {
    expect((await open(hash)).initData).toBe("");
  });
});
