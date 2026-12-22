import { beforeEach, describe, expect, it, vi } from "vitest";
import { callAddonPage, reportAddonPageLeft } from "./addon-pages";

// The client takes fetch when it is made: the panel's answers are given before it is imported.
const panel = vi.hoisted(() => {
  const fetch = vi.fn<(r: Request) => Promise<Response>>();
  globalThis.fetch = fetch as unknown as typeof globalThis.fetch;
  return fetch;
});

const json = (status: number, body: unknown, headers: Record<string, string> = {}) => new Response(JSON.stringify(body), { status, headers: { "Content-Type": "application/json", ...headers } });
const sent: { method: string; path: string; body: string }[] = [];
const answer = (response: () => Response) =>
  panel.mockImplementation(async (r) => {
    sent.push({ method: r.method, path: new URL(r.url).pathname, body: await r.text() });
    return response();
  });

beforeEach(() => {
  sent.length = 0;
  panel.mockReset();
});

describe("a call of an addon's page", () => {
  const call = (more: object = {}) => callAddonPage("tool", "settings", { method: "rules.list", ...more }, new AbortController().signal);

  it("goes to the panel with the panel's own language", async () => {
    answer(() => json(200, { ok: true, result: { total: 12 } }));
    // Whatever a page's message had besides, the language is the panel's word.
    await expect(call({ params: { page: 2 }, deadline_ms: 15000, lang: "xx" })).resolves.toEqual({ ok: true, result: { total: 12 } });
    expect(sent[0]).toMatchObject({ method: "POST", path: "/secret/api/v1/addon-installs/tool/pages/settings/rpc" });
    expect(JSON.parse(sent[0]!.body)).toEqual({ method: "rules.list", params: { page: 2 }, deadline_ms: 15000, lang: "ru" });
  });

  it("brings the addon's own error without a status", async () => {
    answer(() => json(200, { ok: false, error: { code: "no_such_rule", retry: false } }));
    await expect(call()).resolves.toEqual({ ok: false, error: { code: "no_such_rule", retry: false } });
  });

  it("brings the panel's refusal with its status and code", async () => {
    answer(() => json(503, { status: 503, detail: "addon_unavailable" }, { "Retry-After": "5" }));
    await expect(call()).resolves.toEqual({ ok: false, error: { code: "addon_unavailable", retry: true, status: 503, retry_after_s: 5 } });
    answer(() => json(504, { status: 504, detail: "addon_timeout" }));
    await expect(call()).resolves.toEqual({ ok: false, error: { code: "addon_timeout", retry: true, status: 504 } });
    answer(() => json(403, { status: 403, detail: "admin_credential_refused", errors: [{ location: "body.params.token", message: "admin_credential_refused" }] }));
    await expect(call()).resolves.toEqual({ ok: false, error: { code: "admin_credential_refused", retry: false, status: 403 } });
  });

  it("tells no text of the panel's or of a proxy before it", async () => {
    answer(() => json(500, { status: 500, detail: "open /srv/secret/path: no such file" }));
    await expect(call()).resolves.toEqual({ ok: false, error: { code: "failed", retry: true, status: 500 } });
    answer(() => new Response("<html>502 https://panel.test/secret/</html>", { status: 502, headers: { "Content-Type": "text/html" } }));
    await expect(call()).resolves.toEqual({ ok: false, error: { code: "failed", retry: true, status: 502 } });
  });

  it("says the panel did not answer", async () => {
    panel.mockRejectedValue(new TypeError("Failed to fetch"));
    await expect(call()).resolves.toEqual({ ok: false, error: { code: "network", retry: true, status: 0 } });
  });
});

it("a frame that left its page is told of by the page it left", async () => {
  answer(() => new Response(null, { status: 204 }));
  await reportAddonPageLeft("tool", "settings");
  expect(sent).toEqual([{ method: "POST", path: "/secret/api/v1/addon-installs/tool/pages/settings/left", body: "" }]);
});
