import { strict as assert } from "node:assert";
import { readFileSync } from "node:fs";
import test from "node:test";
import { runInNewContext } from "node:vm";

const source = readFileSync(new URL("../server/internal/figmadraft/draft.js", import.meta.url), "utf8");

function fixture() {
  let serial = 0;
  const page = {
    id: "1:1", type: "PAGE", children: [],
    appendChild(n) {
      if (n.parent) n.parent.children = n.parent.children.filter((c) => c !== n);
      n.parent = this;
      this.children.push(n);
    },
  };
  function frame(name, x, w) {
    return {
      id: "2:" + (++serial), type: "FRAME", name, x, y: -200, width: w, height: 200, children: [],
      get absoluteRenderBounds() {
        return { x: this.x - 20, y: this.y, width: this.width + 70, height: this.height };
      },
      clone() {
        const out = frame(this.name, this.x, this.width);
        for (const child of this.children) out.appendChild(child.clone());
        return out;
      },
      findAll() { return this.children; },
      appendChild: page.appendChild,
      remove() { this.parent.children = this.parent.children.filter((c) => c !== this); },
      resize(w, h) {
        if (w > 5000) throw Error("simulated edit failure");
        this.width = w;
        this.height = h;
      },
    };
  }
  const original = frame("Source", 400, 300);
  const child = frame("Nested", 3, 12);
  original.appendChild(child);
  page.appendChild(original);
  page.appendChild(frame("Existing", 900, 400));
  const figma = {
    async getNodeByIdAsync(id) { return id === page.id ? page : page.children.find((n) => n.id === id); },
    async setCurrentPageAsync() {},
    async loadFontAsync(font) {
      if (font.family !== "Noto Sans SC") throw Error("missing typeface");
    },
    async listAvailableFontsAsync() {
      return [{ fontName: { family: "Noto Sans SC", style: "Regular" } }];
    },
  };
  const create = runInNewContext(source + "\ncreateDraft", { figma });
  const options = { page: page.id, sourcePage: page.id, sourceFrame: original.id, samePage: true,
    identifier: "EX-10", key: "stable", plan: { file: "file", name: "Design", node: original.id,
      edits: [{ node: child.id, x: 80 }, { node: original.id, width: 450 }] } };
  const snapshot = () => JSON.stringify(page.children.slice(0, 2), (k, v) => k === "parent" ? undefined : v);
  return { create, options, page, snapshot };
}

test("same-page drafts preserve originals, clear rendered bounds and reuse retries", async () => {
  const { create, options, page, snapshot } = fixture();
  const before = snapshot();
  const result = await create(options);
  assert.equal(result.reused, false);
  assert.equal(snapshot(), before);
  assert.equal(page.children.length, 3);
  const copy = page.children[2];
  assert.match(copy.name, /EX-10/);
  assert.ok(copy.absoluteRenderBounds.x >= 1350 + 160);
  assert.equal(copy.children[0].x, 80);
  assert.equal(copy.width, 450);
  assert.equal((await create(options)).id, result.id);
  assert.equal(page.children.length, 3);
});

test("reject wrong grants and stale edits, and remove only a new failed clone", async () => {
  const { create, options, page, snapshot } = fixture();
  const before = snapshot();
  await assert.rejects(create({ ...options, samePage: false }), /authorization/);
  await assert.rejects(create({ ...options, sourceFrame: "3:4" }), /authorization/);
  options.plan.edits[0].node = page.children[1].id;
  await assert.rejects(create(options), /Unknown source layer/);
  options.plan.edits = [{ node: options.plan.node, width: 6000 }];
  await assert.rejects(create(options), /simulated edit failure/);
  assert.equal(snapshot(), before);
  assert.equal(page.children.length, 2);
});

test("two-step edits accept only new IDs and never delete the source", async () => {
  const { create, options, page, snapshot } = fixture();
  const before = snapshot();
  const blank = await create({ ...options, plan: { ...options.plan, edits: [] } });
  const copy = page.children[2];
  const approved = { ...options, editingCopy: true };
  const plan = { ...options.plan, node: blank.id };
  await assert.rejects(create({ ...approved, plan }), /Unknown source layer/);
  await assert.rejects(create({ ...approved, plan: options.plan }), /authorization/);
  const edits = [{ node: copy.children[0].id, x: 240 }, { node: copy.id, width: 800 }];
  await create({ ...approved, plan: { ...plan, edits } });
  assert.equal(page.children.length, 3);
  assert.equal(copy.width, 800);
  assert.equal(copy.children[0].x, 240);
  assert.equal(snapshot(), before);
});

test("a missing local font falls back only inside a newly created copy", async () => {
  const { create, options, page, snapshot } = fixture();
  const blank = await create({ ...options, plan: { ...options.plan, edits: [] } });
  const copy = page.children[2];
  const label = copy.children[0];
  Object.assign(label, {
    type: "TEXT", characters: "Original", fontName: { family: "PingFang SC", style: "Regular" },
    getRangeAllFontNames() { return [this.fontName]; },
  });
  const before = snapshot();
  await create({ ...options, editingCopy: true, plan: { ...options.plan, node: blank.id, edits: [{ node: label.id, text: "New" }] } });
  assert.equal(label.fontName.family, "Noto Sans SC");
  assert.equal(label.characters, "New");
  assert.equal(snapshot(), before);
});
