import { describe, expect, it } from "vitest";
import { t } from "../../../i18n";
import { extProbeReason } from "./text";

describe("why the check of an external proxy found no way out", () => {
  it("points at the proxy's fields, by its type where the server closed the connection", () => {
    expect(extProbeReason("vless", "reality_auth")).toBe(t("serverRouting.outbounds.probeErr.reality_auth"));
    expect(extProbeReason("vless", "proxy_closed")).toBe(t("serverRouting.outbounds.probeErr.proxy_closed.vless"));
    expect(extProbeReason("shadowsocks", "proxy_closed")).toBe(t("serverRouting.outbounds.probeErr.proxy_closed.shadowsocks"));
    expect(extProbeReason("socks5", "timeout")).toBe(t("serverRouting.outbounds.probeErr.timeout"));
  });
  it("says what every check says of the rest, and the code of one it does not know", () => {
    expect(extProbeReason("vless", "https_timeout")).toBe(t("cascade.probeErr.https_timeout"));
    expect(extProbeReason("http", undefined)).toBe(t("cascade.probeErr.failed"));
    expect(extProbeReason("vless", "something_new")).toBe("something_new");
  });
});
