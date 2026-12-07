import { beforeEach, describe, expect, it, vi } from "vitest";
import { t } from "../i18n";
import { api, ApiError, errorText, setCsrf, unwrap, worthRetry } from "./client";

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

describe("a failed read asked again", () => {
  it("is one the panel did not refuse for the request itself, twice at most", () => {
    expect(worthRetry(0, new ApiError(503, {}))).toBe(true);
    expect(worthRetry(1, new ApiError(0, { detail: "timeout" }))).toBe(true);
    expect(worthRetry(2, new ApiError(502, {}))).toBe(false);
    for (const status of [400, 401, 403, 404, 409, 422, 429]) expect(worthRetry(0, new ApiError(status, {}))).toBe(false);
  });
});
