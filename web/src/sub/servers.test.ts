import { describe, expect, it } from "vitest";
import { serversBlock } from "./servers";

const nodes = ["🇳🇱 Amsterdam", "🇩🇪 Frankfurt"];

describe("serversBlock", () => {
  it("lists the servers by sections when the panel sent them, the ones in none first with no heading", () => {
    const sections = [
      { name: "", servers: ["🇳🇱 Vision"] },
      { name: "Fast", servers: ["🇳🇱 XHTTP", "🇩🇪 XHTTP"] },
    ];
    expect(serversBlock({ sections, locations: nodes })).toEqual({ sections });
  });

  it("leaves a block without servers out", () => {
    expect(serversBlock({ sections: [{ name: "", servers: [] }, { name: "Fast", servers: ["🇳🇱 XHTTP"] }] })).toEqual({ sections: [{ name: "Fast", servers: ["🇳🇱 XHTTP"] }] });
  });

  it("lists the nodes when no server is in a section", () => {
    expect(serversBlock({ locations: nodes })).toEqual({ nodes });
    expect(serversBlock({ sections: [{ name: "Fast", servers: [] }], locations: nodes })).toEqual({ nodes });
  });

  it("shows nothing with neither", () => {
    expect(serversBlock({})).toBeNull();
    expect(serversBlock({ sections: [], locations: [] })).toBeNull();
  });
});
