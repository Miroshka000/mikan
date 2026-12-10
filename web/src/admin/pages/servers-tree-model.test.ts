import { describe, expect, it } from "vitest";
import { nodeBox, serversDraftOf, shownNodes, ticked, withInbound, withNode, type ServersDraft } from "./servers-tree-model";

// What the tree reads of a protocol: node 1 has three, node 2 one.
const protocol = (id: number, node_id: number) => ({ id, node_id });
const p10 = protocol(10, 1);
const p11 = protocol(11, 1);
const p12 = protocol(12, 1);
const node1 = [p10, p11, p12];
const p20 = protocol(20, 2);
const node2 = [p20];

/** A draft of the nodes chosen whole and the protocols alone, beside what else it chose (node 3,
 * protocol 30): every click below has to keep that. */
const draft = (nodes: number[], inbounds: number[]): ServersDraft => ({ all: false, nodes: new Set([3, ...nodes]), inbounds: new Set([30, ...inbounds]) });

describe("a protocol ticked", () => {
  it("takes a node with no other protocol whole: the protocols added to it later come in too (#402)", () => {
    const d = withInbound(draft([], []), p20, node2, true);
    expect(d).toEqual(draft([2], []));
    expect(ticked(d, protocol(21, 2))).toBe(true);
  });
  it("takes the node whole once no protocol of it is left unticked, and drops them as chosen alone", () => {
    expect(withInbound(draft([], [10, 12]), p11, node1, true)).toEqual(draft([1], []));
  });
  it("is just that one while another protocol of its node stays unticked", () => {
    expect(withInbound(draft([], []), p10, node1, true)).toEqual(draft([], [10]));
    expect(withInbound(draft([], [10]), p11, node1, true)).toEqual(draft([], [10, 11]));
  });
  it("after it was unticked of a whole node takes the node whole again", () => {
    const off = withInbound(draft([1], []), p11, node1, false);
    expect(withInbound(off, p11, node1, true)).toEqual(draft([1], []));
  });
});

describe("a protocol unticked", () => {
  it("of a whole node leaves its other protocols, each alone", () => {
    expect(withInbound(draft([1], []), p11, node1, false)).toEqual(draft([], [10, 12]));
  });
  it("of a whole node with no other protocol leaves nothing of the node", () => {
    expect(withInbound(draft([2], []), p20, node2, false)).toEqual(draft([], []));
  });
  it("chosen alone is just taken out", () => {
    expect(withInbound(draft([], [10, 11]), p10, node1, false)).toEqual(draft([], [11]));
  });
});

describe("a node clicked", () => {
  it("ticked, is whole and none of its protocols stays chosen alone", () => {
    expect(withNode(draft([], [10, 11]), 1, node1, true)).toEqual(draft([1], []));
  });
  it("unticked, leaves nothing of it", () => {
    expect(withNode(draft([1], [10]), 1, node1, false)).toEqual(draft([], []));
  });
});

describe("the tree's boxes", () => {
  it("show a node on when whole, some while protocols of it are chosen alone, off with none", () => {
    expect(nodeBox(draft([1], []), 1, node1)).toBe("on");
    expect(nodeBox(draft([], [11]), 1, node1)).toBe("some");
    expect(nodeBox(draft([], []), 1, node1)).toBe("off");
  });
  it("show a node whose protocols were saved one by one as saved, not as whole", () => {
    const saved = serversDraftOf({ all: false, nodes: [], inbounds: [10, 11, 12] });
    expect(saved.nodes.size).toBe(0);
    expect(nodeBox(saved, 1, node1)).toBe("some");
    expect(node1.every((i) => ticked(saved, i))).toBe(true);
  });
});

describe("the tree", () => {
  const tree: [number, typeof node1][] = [
    [1, node1],
    [2, node2],
  ];

  it("shows the nodes chosen whole that have no protocols now after the others, with none under them", () => {
    const d = serversDraftOf({ all: false, nodes: [5, 1, 4], inbounds: [11] });
    expect(shownNodes(tree, d)).toEqual([...tree, [5, []], [4, []]]);
  });
  it("adds no node for a protocol chosen alone", () => {
    expect(shownNodes(tree, serversDraftOf({ all: false, nodes: [2], inbounds: [77] }))).toEqual(tree);
  });
  it("shows a node with no protocols ticked, and drops it once unticked", () => {
    const d = serversDraftOf({ all: false, nodes: [5], inbounds: [] });
    expect(nodeBox(d, 5, [])).toBe("on");
    const off = withNode(d, 5, [], false);
    expect(off.nodes.size).toBe(0);
    expect(shownNodes(tree, off)).toEqual(tree);
  });
});

describe("a click", () => {
  /** A draft of every server: what a click gives back shows whether it kept `all`. */
  const every = (nodes: number[], inbounds: number[]): ServersDraft => ({ ...draft(nodes, inbounds), all: true });

  it("keeps all as it is and changes nothing in the draft it was given", () => {
    const whole = every([1], [20]);
    const alone = every([], [20]);
    const lastLeft = every([], [10, 12]);
    expect(withInbound(whole, p10, node1, false)).toEqual(every([], [11, 12, 20]));
    expect(withNode(whole, 2, node2, true)).toEqual(every([1, 2], []));
    expect(withInbound(alone, p10, node1, true)).toEqual(every([], [10, 20]));
    expect(withInbound(lastLeft, p11, node1, true)).toEqual(every([1], []));
    // The drafts given are the form's state: React sees a change only in a new one.
    expect([whole, alone, lastLeft]).toEqual([every([1], [20]), every([], [20]), every([], [10, 12])]);
  });
});
