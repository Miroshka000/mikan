import { afterEach, describe, expect, it, vi } from "vitest";
import { XHTTP_DEFAULT, type XHTTP } from "./xhttp";
import { defaultDataKey, namedPlacement, strongTuning, token, withClientDataPlacement, withDataPlacement, withObfs, withUploadMethod } from "./xhttp-model";

/** The core's defaults with `edit` made. */
const tuning = (edit: Partial<XHTTP> = {}): XHTTP => ({ ...XHTTP_DEFAULT, ...edit });

/** Random bytes that give the token "azazvb": each byte is taken modulo the 26 letters. */
const fixedRandom = () =>
  vi.stubGlobal("crypto", {
    getRandomValues: (a: Uint8Array) => {
      a.set([0, 25, 26, 51, 255, 1]);
      return a;
    },
  });

afterEach(() => vi.unstubAllGlobals());

describe("token", () => {
  it("is six small Latin letters", () => {
    expect(token()).toMatch(/^[a-z]{6}$/);
  });
  it("takes each random byte modulo the alphabet", () => {
    fixedRandom();
    expect(token()).toBe("azazvb");
  });
});

describe("the name of the upload data", () => {
  it("is needed in a header or a cookie only", () => {
    expect(namedPlacement("header")).toBe(true);
    expect(namedPlacement("cookie")).toBe(true);
    for (const p of ["", "body", "auto", "path", "query", "Header", undefined]) expect(namedPlacement(p)).toBe(false);
  });
  it("is X-Data in a header and x_data anywhere else", () => {
    expect(defaultDataKey("header")).toBe("X-Data");
    expect(defaultDataKey("cookie")).toBe("x_data");
    expect(defaultDataKey("body")).toBe("x_data");
    expect(defaultDataKey("")).toBe("x_data");
    expect(defaultDataKey(undefined)).toBe("x_data");
  });
});

describe("strongTuning", () => {
  it("lets older apps connect with the core's defaults, the path and the body", () => {
    expect(strongTuning(tuning())).toBe(false);
    expect(strongTuning(tuning({ session_placement: "path", seq_placement: "path", uplink_data_placement: "body" }))).toBe(false);
  });
  it("takes a placement or an obfuscation the tuning has not got as the default", () => {
    expect(strongTuning(tuning({ session_placement: undefined, seq_placement: undefined, uplink_data_placement: undefined }))).toBe(false);
    expect(strongTuning(tuning({ x_padding_obfs_mode: undefined }))).toBe(false);
  });
  it("leaves the padding's size, the mode and the reuse of connections to any app", () => {
    expect(strongTuning(tuning({ x_padding_bytes: "1000-4000", x_padding_key: "abc", mode: "packet-up", xmux_max_concurrency: "4-8", no_sse_header: true }))).toBe(false);
  });
  it("keeps older apps out with the padding obfuscated", () => {
    expect(strongTuning(tuning({ x_padding_obfs_mode: true }))).toBe(true);
  });
  it("keeps older apps out with an upload method of the server's or the apps' own, POST too", () => {
    expect(strongTuning(tuning({ uplink_http_method: "PUT" }))).toBe(true);
    expect(strongTuning(tuning({ uplink_http_method: "POST" }))).toBe(true);
    expect(strongTuning(tuning({ client_uplink_http_method: "POST" }))).toBe(true);
    expect(strongTuning(tuning({ client_uplink_http_method: "GET" }))).toBe(true);
  });
  it("keeps older apps out with the apps' data in a place of their own, the body too", () => {
    expect(strongTuning(tuning({ client_uplink_data_placement: "body" }))).toBe(true);
    expect(strongTuning(tuning({ client_uplink_data_placement: "cookie" }))).toBe(true);
  });
  it("keeps older apps out with the session id, the request number or the data moved", () => {
    for (const p of ["query", "header", "cookie"] as const) {
      expect(strongTuning(tuning({ session_placement: p }))).toBe(true);
      expect(strongTuning(tuning({ seq_placement: p }))).toBe(true);
    }
    for (const p of ["header", "cookie", "auto"] as const) expect(strongTuning(tuning({ uplink_data_placement: p }))).toBe(true);
  });
  it("takes a method or a place of the apps' data the tuning has not got as one of its own", () => {
    expect(strongTuning(tuning({ uplink_http_method: undefined }))).toBe(true);
    expect(strongTuning(tuning({ client_uplink_http_method: undefined }))).toBe(true);
    expect(strongTuning(tuning({ client_uplink_data_placement: undefined }))).toBe(true);
  });
});

describe("withUploadMethod", () => {
  it("puts packet-up with a GET of the server's or the apps'", () => {
    const x = tuning({ mode: "stream-one" });
    expect(withUploadMethod(x, "uplink_http_method", "GET")).toStrictEqual(tuning({ mode: "packet-up", uplink_http_method: "GET" }));
    expect(withUploadMethod(x, "client_uplink_http_method", "GET")).toStrictEqual(tuning({ mode: "packet-up", client_uplink_http_method: "GET" }));
  });
  it("keeps the mode with any other method, packet-up included", () => {
    const x = tuning({ mode: "stream-up", uplink_http_method: "GET", client_uplink_http_method: "GET" });
    expect(withUploadMethod(x, "uplink_http_method", "PUT")).toStrictEqual({ ...x, uplink_http_method: "PUT" });
    expect(withUploadMethod(x, "uplink_http_method", "")).toStrictEqual({ ...x, uplink_http_method: "" });
    expect(withUploadMethod(x, "client_uplink_http_method", "PATCH")).toStrictEqual({ ...x, client_uplink_http_method: "PATCH" });
    expect(withUploadMethod(tuning({ mode: "packet-up" }), "client_uplink_http_method", "")).toStrictEqual(tuning({ mode: "packet-up" }));
  });
});

describe("withDataPlacement", () => {
  it("puts packet-up and names the data in a header or a cookie", () => {
    expect(withDataPlacement(tuning({ mode: "stream-one" }), "header")).toStrictEqual(tuning({ uplink_data_placement: "header", mode: "packet-up", uplink_data_key: "X-Data" }));
    expect(withDataPlacement(tuning(), "cookie")).toStrictEqual(tuning({ uplink_data_placement: "cookie", mode: "packet-up", uplink_data_key: "x_data" }));
    expect(withDataPlacement(tuning({ uplink_data_key: undefined }), "header").uplink_data_key).toBe("X-Data");
  });
  it("keeps the name the data have, the apps' own not taken", () => {
    expect(withDataPlacement(tuning({ uplink_data_key: "Up", client_uplink_data_key: "Mine" }), "cookie")).toStrictEqual(
      tuning({ uplink_data_placement: "cookie", mode: "packet-up", uplink_data_key: "Up", client_uplink_data_key: "Mine" }),
    );
    expect(withDataPlacement(tuning({ client_uplink_data_key: "Mine" }), "header").uplink_data_key).toBe("X-Data");
  });
  it("keeps the mode and the name in the body or auto", () => {
    const x = tuning({ mode: "stream-up", uplink_data_placement: "header", uplink_data_key: "Up" });
    for (const v of ["", "body", "auto"] as const) expect(withDataPlacement(x, v)).toStrictEqual({ ...x, uplink_data_placement: v });
    expect(withDataPlacement(tuning(), "auto")).toStrictEqual(tuning({ uplink_data_placement: "auto" }));
  });
});

describe("withClientDataPlacement", () => {
  it("puts packet-up and gives the apps' data the server's name in a header or a cookie", () => {
    const x = tuning({ mode: "stream-one", uplink_data_key: "Up" });
    expect(withClientDataPlacement(x, "header")).toStrictEqual({ ...x, client_uplink_data_placement: "header", mode: "packet-up", client_uplink_data_key: "Up" });
    expect(withClientDataPlacement(x, "cookie").client_uplink_data_key).toBe("Up");
  });
  it("names the data X-Data in a header and x_data in a cookie while the server has no name", () => {
    expect(withClientDataPlacement(tuning(), "header")).toStrictEqual(tuning({ client_uplink_data_placement: "header", mode: "packet-up", client_uplink_data_key: "X-Data" }));
    expect(withClientDataPlacement(tuning({ uplink_data_key: undefined, client_uplink_data_key: undefined }), "cookie").client_uplink_data_key).toBe("x_data");
  });
  it("keeps the apps' own name", () => {
    expect(withClientDataPlacement(tuning({ uplink_data_key: "Up", client_uplink_data_key: "Mine" }), "cookie")).toStrictEqual(
      tuning({ uplink_data_key: "Up", client_uplink_data_key: "Mine", client_uplink_data_placement: "cookie", mode: "packet-up" }),
    );
  });
  it("keeps the mode and the name in the body or as the server", () => {
    const x = tuning({ mode: "stream-one", uplink_data_key: "Up", client_uplink_data_placement: "header", client_uplink_data_key: "" });
    for (const v of ["", "body"] as const) expect(withClientDataPlacement(x, v)).toStrictEqual({ ...x, client_uplink_data_placement: v });
  });
});

describe("withObfs", () => {
  it("gives the padding a random key when turned on without one", () => {
    fixedRandom();
    expect(withObfs(tuning({ mode: "packet-up" }), true)).toStrictEqual(tuning({ mode: "packet-up", x_padding_obfs_mode: true, x_padding_key: "azazvb" }));
    expect(withObfs(tuning({ x_padding_key: undefined }), true).x_padding_key).toBe("azazvb");
  });
  it("keeps the key the padding has", () => {
    expect(withObfs(tuning({ x_padding_key: "pad" }), true)).toStrictEqual(tuning({ x_padding_obfs_mode: true, x_padding_key: "pad" }));
  });
  it("turns off and keeps the key, an empty one too", () => {
    expect(withObfs(tuning({ x_padding_obfs_mode: true, x_padding_key: "pad" }), false)).toStrictEqual(tuning({ x_padding_key: "pad" }));
    expect(withObfs(tuning({ x_padding_obfs_mode: true }), false)).toStrictEqual(tuning());
    expect(withObfs(tuning({ x_padding_key: undefined }), false)).toStrictEqual(tuning({ x_padding_key: undefined }));
  });
});

describe("a change of the tuning", () => {
  it("leaves the tuning it was made from as it was", () => {
    fixedRandom();
    const x = tuning({ mode: "stream-one", uplink_data_key: "Up" });
    const before = structuredClone(x);
    withUploadMethod(x, "uplink_http_method", "GET");
    withUploadMethod(x, "client_uplink_http_method", "GET");
    withDataPlacement(x, "header");
    withClientDataPlacement(x, "cookie");
    withObfs(x, true);
    expect(x).toStrictEqual(before);
  });
});
