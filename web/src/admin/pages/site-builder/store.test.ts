import { describe, expect, it } from "vitest";
import { relinkFields, SiteGenerator, type BlockData, type FieldSpec } from "../../../lib/site-builder";
import { EditorStore, pathRefusal } from "./store";

/** A site of a few pages whose first page links to the second twice: its hero and a CTA. */
function editor() {
  const store = new EditorStore(new SiteGenerator().random("links", "en"), "links", true);
  const [, second, third] = store.doc.pages;
  store.addBlock("cta");
  const cta = store.page.blocks.find((b) => b.t === "cta")!;
  store.setIn(cta.id, "page", second!.path);
  return { store, second: second!, third: third!, ctaId: cta.id };
}

const links = (store: EditorStore) => store.doc.pages[0]!.blocks.filter((b) => b.t === "hero" || b.t === "cta").map((b) => b.page);

describe("the links between the pages of a site", () => {
  it("follow a page to its new address", () => {
    const { store, second } = editor();
    expect(links(store)).toEqual([second.path, second.path]);
    store.setPage(second.id, { path: "menu" });
    expect(store.doc.pages[1]!.path).toBe("menu");
    expect(links(store)).toEqual(["menu", "menu"]);
  });

  it("stay where they were when the address is taken or empty", () => {
    const { store, second, third } = editor();
    store.setPage(second.id, { path: third.path });
    store.setPage(second.id, { path: "" });
    expect(store.doc.pages[1]!.path).toBe(second.path);
    expect(links(store)).toEqual([second.path, second.path]);
  });

  it("lead to the first page when their page is removed, and others keep theirs", () => {
    const { store, second, third, ctaId } = editor();
    store.setIn(ctaId, "page", third.path);
    store.removePage(second.id);
    expect(store.doc.pages.some((p) => p.id === second.id)).toBe(false);
    expect(links(store)).toEqual(["", third.path]);
  });

  it("come back with the address on undo", () => {
    const { store, second } = editor();
    store.setPage(second.id, { path: "menu" });
    store.undo();
    expect(store.doc.pages[1]!.path).toBe(second.path);
    expect(links(store)).toEqual([second.path, second.path]);
  });

  it("are found in the rows of a block's list too", () => {
    const fields: FieldSpec[] = [
      { key: "title", kind: "text" },
      { key: "items", kind: "items", of: [{ key: "page", kind: "page" }, { key: "label", kind: "text" }] },
    ];
    const block: BlockData = { id: "b", t: "list", title: "recipes", items: [{ page: "recipes", label: "recipes" }, { page: "about", label: "about" }] };
    const out = relinkFields(block, fields, "recipes", "menu");
    expect(out).toEqual({ ...block, items: [{ page: "menu", label: "recipes" }, { page: "about", label: "about" }] });
    expect((out.items as unknown[])[1]).toBe((block.items as unknown[])[1]);
    expect(relinkFields(block, fields, "contacts", "menu")).toBe(block);
  });
});

describe("the address typed for a page", () => {
  it("is refused when it leaves no letter or digit, or another page has it; its own or a new one is not", () => {
    const { store, second, third } = editor();
    const pages = store.doc.pages;
    expect(pathRefusal(pages, second.id, "  ")).toBe("pathEmpty");
    expect(pathRefusal(pages, second.id, "Меню!")).toBe("pathEmpty");
    expect(pathRefusal(pages, second.id, third.path.toUpperCase())).toBe("pathTaken");
    expect(pathRefusal(pages, second.id, second.path)).toBeNull();
    expect(pathRefusal(pages, second.id, "Menu card")).toBeNull();
  });
});
