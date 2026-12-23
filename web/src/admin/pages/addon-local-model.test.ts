import { describe, expect, it } from "vitest";
import { readAddonFile } from "./addon-local-model";

const MAX = 16;
const read = (...parts: BlobPart[]) => readAddonFile(new Blob(parts), MAX);

describe("a file of an addon", () => {
  it("is read as it is, its byte order mark and line ends with it", async () => {
    expect(await read("\uFEFF{}\r\n ")).toEqual({ text: "\uFEFF{}\r\n " });
  });
  it("is refused when it cannot be sent as it is", async () => {
    expect(await read()).toEqual({ wrong: "empty" });
    expect(await read("x".repeat(MAX + 1))).toEqual({ wrong: "tooLarge" });
    expect(await read(new Uint8Array([0x7b, 0xff, 0x7d]))).toEqual({ wrong: "notText" });
  });
});
