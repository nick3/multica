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
  return { create, options, page, snapshot, figma };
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

test("a review correction only widens one verified label and preserves the right edge", async () => {
  const { create, options, page, snapshot, figma } = fixture();
  const before = snapshot();
  await create(options);
  const copy = page.children[2];
  copy.layoutMode = "NONE";
  const label = copy.children[0];
  Object.assign(label, {
    type: "TEXT", characters: "Updated", fontSize: 14, textAutoResize: "NONE", textAlignHorizontal: "CENTER",
    getRangeAllFontNames() { return [{ family: "Noto Sans SC", style: "Regular" }]; },
  });
  const originalLookup = figma.getNodeByIdAsync;
  figma.getNodeByIdAsync = (id) => id === label.id ? label : originalLookup(id);
  const script = readFileSync(new URL("../server/internal/figmadraft/label_repair.js", import.meta.url), "utf8");
  const repair = runInNewContext(script + "\nalignLabel", { figma });
  const params = {
    page: page.id, frame: copy.id, marker: "Multica · " + options.key,
    label: { Node: label.id, Text: label.characters, X: label.x, Y: label.y, Width: label.width,
      Height: label.height, FontSize: label.fontSize, NewWidth: label.width + 10 },
  };
  await assert.rejects(repair({ ...params, frame: options.sourceFrame }), /target changed/);
  await assert.rejects(repair({ ...params, marker: "unrelated" }), /target changed/);
  const right = label.x + label.width;
  const result = await repair(params);
  assert.deepEqual([...result.mutatedNodeIds], [label.id]);
  assert.equal(label.x + label.width, right);
  assert.equal(label.width, params.label.NewWidth);
  assert.equal(label.textAlignHorizontal, "RIGHT");
  await assert.rejects(repair(params), /target changed/);
  assert.equal(page.children.length, 3);
  assert.equal(snapshot(), before);
});

test("a registered frame inside a section is copied onto the page, never into the section", async () => {
  const { create, options, page, figma, snapshot } = fixture();
  const src = page.children[0];
  const section = { id: "5:1", type: "SECTION", name: "Release", parent: page, children: [src],
    x: 2000, y: 900, width: 1200, height: 900 };
  page.children[0] = section;
  src.parent = section;
  const lookup = figma.getNodeByIdAsync;
  figma.getNodeByIdAsync = async id => id === src.id ? src : lookup(id);
  const before = snapshot();
  const result = await create(options);
  assert.equal(result.source, src.id);
  assert.equal(page.children[2].parent, page);
  assert.ok(page.children[2].x > section.x + section.width);
  assert.equal(page.children[2].y, section.y + src.y);
  assert.equal(snapshot(), before);
  assert.equal((await create(options)).id, result.id);
});

test("a section cannot authorize a foreign page, a nested component or a different frame", async () => {
  const { create, options, page, snapshot } = fixture();
  const src = page.children[0];
  for (const parent of [
    {type: "SECTION", id: "5:1", parent: {type: "PAGE", id: "8:2"}},
    {type: "FRAME", id: "5:1", parent: page},
    {type: "SECTION", id: "5:1", parent: {type: "COMPONENT", id: "9:1", parent: page}},
  ]) {
    src.parent = parent;
    const before = snapshot();
    await assert.rejects(create(options), /source|page/);
    assert.equal(snapshot(), before);
  }
  src.parent = {type: "SECTION", id: "5:1", parent: page};
  await assert.rejects(create({...options, sourceFrame: "2:9"}), /authorization/);
});

test("copy and edit a section's component set without changing the original variants", async () => {
  const { create, options, page, figma, snapshot } = fixture();
  const src = page.children[0];
  src.type = "COMPONENT_SET";
  src.children[0].type = "COMPONENT";
  const clone = src.clone.bind(src);
  src.clone = () => {
    const next = clone();
    next.type = "COMPONENT_SET";
    next.children[0].type = "COMPONENT";
    return next;
  };
  const section = { id: "7:1", type: "SECTION", name: "Variants", parent: page, children: [src],
    x: 600, y: 100, width: 1800, height: 1000 };
  page.children[0] = section;
  src.parent = section;
  const lookup = figma.getNodeByIdAsync;
  figma.getNodeByIdAsync = async id => id === src.id ? src : lookup(id);
  const before = snapshot();
  options.plan.edits = [];
  const result = await create(options);
  assert.equal(result.source, src.id);
  const copy = page.children[2];
  assert.equal(copy.type, "COMPONENT_SET");
  assert.equal(copy.parent, page);
  assert.equal((await create(options)).id, copy.id);
  const plan = { ...options.plan, node: copy.id, edits: [{node: copy.children[0].id, x: 85}] };
  await create({...options, editingCopy: true, plan});
  assert.equal(copy.children[0].x, 85);
  assert.equal(snapshot(), before);
});

test("editable flow adds screens once and preserves the source through retries and errors", async () => {
  const script = readFileSync(new URL("../server/internal/figmadraft/flow.js", import.meta.url), "utf8");
  const { figma, page, snapshot } = fixture();
  const before = snapshot();
  let id = 0;
  const create = type => {
    const layer = {id:"9:"+ ++id,type,name:"",children:[],appendChild:page.appendChild,
      resize(width,height) { this.width=width; this.height=height; },
      remove() { this.parent.children=this.parent.children.filter(c=>c!==this); }};
    page.appendChild(layer);
    return layer;
  };
  Object.assign(figma,{currentPage:page,createFrame:()=>create("FRAME"),createText:()=>create("TEXT"),
    createRectangle:()=>create("RECTANGLE"),createEllipse:()=>create("ELLIPSE")});
  const flow=runInNewContext(script+"\ncreateFlow",{figma});
  const plan={page:page.id,node:page.children[0].id,title:"States",file:"demo",marker:"Multica flow · test",
    layout:{width:320,height:600,columns:3,common:[["rect",0,0,320,44,"0069bf",0]],
      screens:Array.from({length:12},(_,i)=>({name:"Screen "+i,layers:[["text",20,8,240,24,"ffffff",16,"Title "+i]]}))}};
  const result=await flow(plan);
  assert.equal(result.screens.length,12);
  assert.equal(page.children[2].children[1].children[1].characters,"Title 1");
  assert.ok(page.children[2].x>1300);
  assert.equal((await flow(plan)).reused,true);
  await assert.rejects(flow({...plan,node:"3:99"}),/source/);
  figma.createText=()=>{throw Error("layout failure");};
  await assert.rejects(flow({...plan,marker:"other"}),/layout failure/);
  assert.equal(page.children.length,3);
  assert.equal(snapshot(),before);
});
