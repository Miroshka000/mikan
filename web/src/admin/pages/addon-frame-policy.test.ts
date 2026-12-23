import { expect, it } from "vitest";
import { endOfBlocked, framePolicy } from "./addon-frame-policy";

const here = { origin: "https://panel.example.com:2053", hostname: "panel.example.com" };
const base = "https://panel.example.com:2053/secret/";
const own = "https://panel.example.com:2053/_a/k/subs/0a/index.html";
const onDomain = "https://addons.example.com:2053/ui/subs/0a/index.html";

it("the frames are held to the pages: nothing else of the panel's origin, nor of the addons' domain", () => {
  expect(framePolicy(own, here, base)).toBe("frame-src https://panel.example.com:2053/_a/ https://panel.example.com:2053/secret/addons-ui/");
  expect(framePolicy(onDomain, here, base)).toBe("frame-src https://panel.example.com:2053/_a/ https://panel.example.com:2053/secret/addons-ui/ https://addons.example.com:*/ui/");
  expect(framePolicy(own, { origin: "https://[2001:db8::1]:2053", hostname: "[2001:db8::1]" }, base)).toBeUndefined();
});

it.each<[string, string, string, string, "stale" | "left"]>([
  ["the page's domain, new to the tab", onDomain, "https://addons.example.com:2053", "frame-src 'self'", "stale"],
  ["another path of the domain", onDomain, "https://addons.example.com:2053", "frame-src 'self' https://addons.example.com:*/ui/; base-uri 'self'", "left"],
  ["another host", onDomain, "https://evil.example", "frame-src 'self'", "left"],
  ["another path of the panel", own, "https://panel.example.com:2053/", "frame-src https://panel.example.com:2053/_a/", "left"],
  ["an address of data", own, "data", "frame-src 'self'", "left"],
])("a blocked frame: %s", (_, frameURL, blockedURI, originalPolicy, end) => {
  expect(endOfBlocked({ blockedURI, originalPolicy }, frameURL, here)).toBe(end);
});
