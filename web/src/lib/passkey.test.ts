import { afterEach, describe, expect, it, vi } from "vitest";
import { forgetPasskey } from "./passkey";

describe("forgetPasskey", () => {
  afterEach(() => {
    vi.unstubAllGlobals();
  });

  it("tells the browser the panel has the key no more", async () => {
    const signalUnknownCredential = vi.fn(() => Promise.resolve());
    vi.stubGlobal("PublicKeyCredential", { signalUnknownCredential });
    await forgetPasskey("panel.example", "AAEC");
    expect(signalUnknownCredential).toHaveBeenCalledWith({ rpId: "panel.example", credentialId: "AAEC" });
  });

  it("leaves a browser without the Signal API as it is", async () => {
    vi.stubGlobal("PublicKeyCredential", {});
    await expect(forgetPasskey("panel.example", "AAEC")).resolves.toBeUndefined();
    vi.stubGlobal("PublicKeyCredential", undefined);
    await expect(forgetPasskey("panel.example", "AAEC")).resolves.toBeUndefined();
  });

  it("takes the browser's refusal quietly", async () => {
    vi.stubGlobal("PublicKeyCredential", { signalUnknownCredential: () => Promise.reject(new DOMException("other domain", "SecurityError")) });
    await expect(forgetPasskey("other.example", "AAEC")).resolves.toBeUndefined();
  });
});
