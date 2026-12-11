import { beforeEach, describe, expect, it, vi } from "vitest";
import { t } from "../i18n";
import { api, ApiError, errorText, knownCodeText, setCsrf, unwrap, worthRetry } from "./client";

// The client takes fetch when it is made: the panel's answers are given before it is imported.
const panel = vi.hoisted(() => {
  const fetch = vi.fn<(r: Request) => Promise<Response>>();
  globalThis.fetch = fetch as unknown as typeof globalThis.fetch;
  return fetch;
});

const refused = (e: unknown) => unwrap(Promise.reject(e)).then(() => undefined, (err: unknown) => err);
const json = (status: number, body: unknown) => new Response(JSON.stringify(body), { status, headers: { "Content-Type": "application/json" } });

describe("a change refused for its CSRF token", () => {
  // The session as the panel has it now: a sign-in in another tab gave it a new token.
  let session = { admin: 1, token: "new" };
  const sent: { method: string; path: string; token: string | null; body: string }[] = [];

  beforeEach(() => {
    session = { admin: 1, token: "new" };
    sent.length = 0;
    panel.mockReset();
    panel.mockImplementation(async (r) => {
      const path = new URL(r.url).pathname;
      sent.push({ method: r.method, path, token: r.headers.get("X-CSRF-Token"), body: await r.text() });
      if (path.endsWith("/auth/me")) return json(200, { admin: { id: session.admin, username: "admin", totp_enabled: false }, csrf_token: session.token });
      if (r.headers.get("X-CSRF-Token") !== session.token) return json(403, { status: 403, detail: "csrf" });
      return json(200, { name: "renamed" });
    });
  });

  const rename = () => unwrap(api.PATCH("/api/v1/users/{id}", { params: { path: { id: 5 } }, body: { name: "renamed" } }));

  it("goes once more with the token of the admin's session read anew", async () => {
    setCsrf("old", 1);
    await expect(rename()).resolves.toEqual({ name: "renamed" });
    expect(sent.map((s) => `${s.method} ${s.token}`)).toEqual(["PATCH old", "GET null", "PATCH new"]);
    expect(sent[2]!.body).toBe(sent[0]!.body);
    // The next change goes with the new token at once.
    await rename();
    expect(sent.slice(3).map((s) => `${s.method} ${s.token}`)).toEqual(["PATCH new"]);
  });

  it("stays refused under another admin's session, or when the token read is the one sent", async () => {
    setCsrf("old", 2);
    await expect(rename()).rejects.toMatchObject({ status: 403, detail: "csrf" });
    expect(sent.map((s) => s.method)).toEqual(["PATCH", "GET"]);

    sent.length = 0;
    session.token = "old";
    panel.mockImplementationOnce(async (r) => {
      sent.push({ method: r.method, path: new URL(r.url).pathname, token: r.headers.get("X-CSRF-Token"), body: "" });
      return json(403, { status: 403, detail: "csrf" });
    });
    setCsrf("old", 1);
    await expect(rename()).rejects.toMatchObject({ status: 403 });
    expect(sent.map((s) => s.method)).toEqual(["PATCH", "GET"]);
  });

  it("stays refused for a support operator, whose session is not taken over", async () => {
    setCsrf("old");
    await expect(rename()).rejects.toMatchObject({ status: 403, detail: "csrf" });
    expect(sent.map((s) => s.method)).toEqual(["PATCH"]);
  });
});

describe("a request the panel did not answer", () => {
  it("whose time ran out says so, not that the panel cannot be reached", async () => {
    const e = await refused(new DOMException("signal timed out", "TimeoutError"));
    expect(e).toBeInstanceOf(ApiError);
    expect((e as ApiError).detail).toBe("timeout");
    expect(errorText(e)).toBe(t("errors.timeout"));
  });

  it("that was called off says so", async () => {
    const e = await refused(new DOMException("aborted", "AbortError"));
    expect((e as ApiError).detail).toBe("aborted");
    expect(errorText(e)).toBe(t("errors.aborted"));
  });

  it("that failed on the way is no connection", async () => {
    const e = await refused(new TypeError("Failed to fetch"));
    expect((e as ApiError).status).toBe(0);
    expect(errorText(e)).toBe(t("errors.network"));
  });
});

describe("the text of an error the page does not handle itself", () => {
  const failed = (status: number, body: object = {}, retryAfter = 0) => errorText(new ApiError(status, body, retryAfter));

  it("is the generic one for an error that is not the API's", () => {
    for (const e of [new Error("x"), "text", undefined, null, { status: 404 }]) expect(errorText(e)).toBe(t("errors.generic"));
  });

  it("says why a request got no answer", () => {
    expect(failed(0, { detail: "timeout" })).toBe(t("errors.timeout"));
    expect(failed(0, { detail: "aborted" })).toBe(t("errors.aborted"));
    expect(failed(0, { detail: "network" })).toBe(t("errors.network"));
    expect(failed(0, { detail: "tg_unreachable" })).toBe(t("errors.network"));
    expect(failed(0)).toBe(t("errors.network"));
  });

  it("tells a panel out of free places from a node that is down", () => {
    expect(failed(503, { detail: "no_free_slots" })).toBe(t("errors.noSlots"));
    expect(failed(503, { detail: "tg_unreachable" })).toBe(t("errors.nodeDown"));
    expect(failed(503)).toBe(t("errors.nodeDown"));
  });

  it("gives a refusal its code's text, and says the session is old for a code with none", () => {
    expect(failed(403, { detail: "tg_unreachable" })).toBe(t("errors.api.tg_unreachable"));
    expect(failed(403, { detail: "no_such_code" })).toBe(t("errors.forbidden"));
    expect(failed(403)).toBe(t("errors.forbidden"));
  });

  it("says a thing is not found whatever its code", () => {
    expect(failed(404, { detail: "tg_unreachable" })).toBe(t("errors.notFound"));
    expect(failed(404)).toBe(t("errors.notFound"));
  });

  it("gives refused input the first field's error, else its code's text, else asks to check it", () => {
    const fields = [
      { location: "body.name", message: "name_in_use", value: "VLESS" },
      { location: "body.port", message: "port_in_use", value: "Trojan" },
    ];
    for (const status of [400, 409, 422]) {
      expect(failed(status, { detail: "tg_unreachable", errors: fields })).toBe(t("errors.api.name_in_use", { value: "VLESS" }));
      // A field's empty error does not count, and the next field's is not looked for.
      expect(failed(status, { detail: "tg_unreachable", errors: [{ location: "body.x", message: "" }, ...fields] })).toBe(t("errors.api.tg_unreachable"));
      // An error with no field is no field's.
      expect(failed(status, { detail: "tg_unreachable", errors: [{ message: "name_in_use" }] })).toBe(t("errors.api.tg_unreachable"));
      expect(failed(status, { detail: "no_such_code" })).toBe(t("errors.checkInput"));
      expect(failed(status)).toBe(t("errors.checkInput"));
    }
  });

  it("says how long to wait, a minute when the panel did not say", () => {
    expect(failed(429, {}, 30)).toBe(t("errors.tooMany", { s: 30 }));
    expect(failed(429)).toBe(t("errors.tooMany", { s: 60 }));
    expect(failed(429, {}, Number.NaN)).toBe(t("errors.tooMany", { s: 60 }));
  });

  it("gives any other status its code's text, else calls it the server's error", () => {
    expect(failed(502, { detail: "tg_unreachable" })).toBe(t("errors.api.tg_unreachable"));
    expect(failed(500, { detail: "no_such_code" })).toBe(t("errors.server"));
    expect(failed(500)).toBe(t("errors.server"));
    expect(failed(401)).toBe(t("errors.server"));
  });
});

describe("the text of a code", () => {
  it("is the dictionary's text of a code it has", () => {
    expect(knownCodeText("tg_unreachable")).toBe(t("errors.api.tg_unreachable"));
  });

  it("is none for a code the dictionary lacks, and for no code at all", () => {
    expect(knownCodeText("no_such_code")).toBeUndefined();
    expect(knownCodeText("")).toBeUndefined();
  });
});

describe("a failed read asked again", () => {
  it("is one the panel did not refuse for the request itself, twice at most", () => {
    expect(worthRetry(0, new ApiError(503, {}))).toBe(true);
    expect(worthRetry(1, new ApiError(0, { detail: "timeout" }))).toBe(true);
    expect(worthRetry(2, new ApiError(502, {}))).toBe(false);
    for (const status of [400, 401, 403, 404, 409, 422, 429]) expect(worthRetry(0, new ApiError(status, {}))).toBe(false);
  });
});
