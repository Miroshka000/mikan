import { describe, expect, it } from "vitest";
import { t } from "../i18n";
import { ApiError, errorText, unwrap } from "./client";

const refused = (e: unknown) => unwrap(Promise.reject(e)).then(() => undefined, (err: unknown) => err);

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
