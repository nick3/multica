// The controller supplies a JSON plan, never an executable expression.
async function createDraft({ page, sourcePage, sourceFrame, samePage, editingCopy, identifier, key, plan }) {
  const destination = await figma.getNodeByIdAsync(page);
  if (!destination || destination.type !== "PAGE") throw new Error("Select a draft page");
  await figma.setCurrentPageAsync(destination);
  const marker = "Multica · " + key;
  const edits = plan.edits || [];
  const findPrevious = () => destination.children.filter(node => node.name.endsWith(marker));
  const previous = findPrevious();
  if (previous.length > 1) throw new Error("Review multiple existing drafts");
  const link = id => "https://www.figma.com/design/" + plan.file + "/?node-id=" + id.replace(":", "-");
  const existing = previous[0];
  // A component set may be the approved design (e.g. several page variants).
  // Never accept a standalone component or clone a variant out of its set.
  const designRoot = n => n?.type === "FRAME" || (samePage && n?.type === "COMPONENT_SET");
  const editTarget = n => n?.type === "FRAME" || (samePage && n?.type === "COMPONENT" && n.parent?.type === "COMPONENT_SET");
  if (samePage !== (sourcePage === page) || (samePage && (!sourceFrame || (editingCopy ? plan.node === sourceFrame : plan.node !== sourceFrame)))) {
    throw new Error("Missing explicit same-page authorization");
  }
  if (editingCopy && (!samePage || !existing || existing.id !== plan.node || !designRoot(existing) || existing.name.startsWith("[pending]"))) throw new Error("Check the new frame");
  if (!editingCopy && existing) {
    if (existing.id === plan.node || !designRoot(existing) || existing.name.startsWith("[pending]")) {
      throw new Error("Inspect the incomplete draft before retrying");
    }
    return { reused: true, page, id: existing.id, url: link(existing.id) };
  }
  const source = await figma.getNodeByIdAsync(plan.node);
  // A section can organize a page-level design. Only the exact granted
  // frame may cross that boundary, and edits still require a direct page child.
  const section = !editingCopy && samePage && source && source.id === sourceFrame && source.parent?.type === "SECTION"
    ? source.parent : null;
  const container = section ? section.parent : source?.parent;
  if (!source || !designRoot(source) || container?.type !== "PAGE") {
    throw new Error("Choose a page-level source frame or a frame directly in a page section");
  }
  if (sourcePage && (container.id !== sourcePage || (!editingCopy && sourceFrame && source.id !== sourceFrame))) {
    throw new Error("Check the source page for this product edition");
  }
  const layers = new Map([[source.id, source]]);
  for (const layer of source.findAll(() => true)) layers.set(layer.id, layer);
  const fonts = new Map();
  const textFonts = new Map();
  for (const edit of edits) {
    const layer = layers.get(edit.node);
    if (!layer) throw new Error("Unknown source layer: " + edit.node);
    if (edit.into && !editTarget(layers.get(edit.into))) throw new Error("Missing destination frame");
    if (edit.duplicate && layer === source) throw new Error("Duplicate a source child only");
    if (edit.properties && layer.type !== "INSTANCE") throw new Error("Expected an instance");
    if (edit.text !== undefined) {
      if (layer.type !== "TEXT") throw new Error("Expected editable text");
      const names = layer.characters.length ? layer.getRangeAllFontNames(0, layer.characters.length) : [layer.fontName];
      if (names.length !== 1 || names[0] === figma.mixed) throw new Error("Resolve mixed text styles first");
      for (const name of names) {
        const k = JSON.stringify(name);
        fonts.set(k, name);
        textFonts.set(edit.node, k);
      }
    }
    if (edit.width <= 0 || edit.height <= 0) throw new Error("Use positive bounds");
  }
  const substitutions = new Map();
  let available;
  for (const [k, name] of fonts) {
    try {
      await figma.loadFontAsync(name);
    } catch (error) {
      // Remote Figma sessions may not have the source machine's local
      // typeface. Substitute only on the cloned text being rewritten.
      if (name.family !== "PingFang SC") throw error;
      available = available || await figma.listAvailableFontsAsync();
      const weight = /bold|heavy/i.test(name.style) ? "Bold" : name.style;
      const replacement = available.find(f => f.fontName.family === "Noto Sans SC" && f.fontName.style === weight);
      if (!replacement) throw error;
      await figma.loadFontAsync(replacement.fontName);
      substitutions.set(k, replacement.fontName);
    }
  }
  // Capture the canvas after all asynchronous reads. Use both layout and
  // painted bounds so rotated, overflowing, hidden and shadowed nodes count.
  const stillOnPage = () => !source.removed && (section
    ? !section.removed && source.parent?.id === section.id && section.parent?.type === "PAGE" && section.parent.id === sourcePage
    : source.parent?.type === "PAGE" && (!sourcePage || source.parent.id === sourcePage));
  if ((editingCopy ? !source.name.endsWith(marker) : findPrevious().length > 0) || !stillOnPage()) {
    throw new Error("Canvas changed during preparation. Recheck the draft.");
  }
  function bounds(node) {
    const a = node.absoluteBoundingBox || node;
    const b = node.absoluteRenderBounds || a;
    const rect = [Math.min(a.x,b.x), Math.min(a.y,b.y), Math.max(a.x+a.width,b.x+b.width), Math.max(a.y+a.height,b.y+b.height)];
    if (!rect.every(Number.isFinite)) throw new Error("Unknown canvas bounds");
    return rect;
  }
  const original = destination.children.filter(n => !editingCopy || n.id !== plan.node);
  const occupied = original.map(bounds);
  const signature = nodes => JSON.stringify(nodes.map(n => [n.id,n.name,n.type,n.x,n.y,n.width,n.height,n.rotation,n.visible,n.locked]));
  const before = signature(original);
  const sectionBefore = section && signature(section.children);
  const right = occupied.reduce((edge, r) => Math.max(edge,r[2]), 0);
  const gap = 160;
  const top = samePage ? (section ? section.y + source.y : source.y) : 160;
  const copy = editingCopy ? source : source.clone();
  if (!copy || (!editingCopy && copy.id === source.id) || original.some(n => n.id === copy.id)) throw new Error("Expected a new frame");
  try {
    if (!editingCopy) {
    destination.appendChild(copy);
    copy.name = "[pending] " + marker;
    copy.x = Math.ceil(right + gap);
    copy.y = top;
    }
    // Resolve by tree position before the first change. Verify type and name
    // at every level, including instance children with different cloned IDs.
    const copies = new Map();
    function match(original, clone) {
      if (!clone || clone.id === original.id || original.type !== clone.type || (original !== source && original.name !== clone.name)) {
        throw new Error("Layer hierarchy changed");
      }
      copies.set(original.id, clone);
      if (!("children" in original)) return;
      if (!("children" in clone) || original.children.length !== clone.children.length) {
        throw new Error("Layer count changed");
      }
      const children = clone.children;
      original.children.forEach((child, index) => match(child, children[index]));
    }
    if (editingCopy) {
      for (const [id, layer] of layers) copies.set(id, layer);
    } else {
      match(source, copy);
    }
    const changed = [];
    const inCopy = node => {
      for (let n = node; n && n.type !== "PAGE"; n = n.parent) {
        if (n.id === copy.id) return true;
      }
      return false;
    };
    for (const edit of edits) {
      let node = copies.get(edit.node);
      if (!node || node.removed || !inCopy(node)) throw new Error("Recheck the source hierarchy");
      if (edit.duplicate) {
        const parent = edit.into ? copies.get(edit.into) : node.parent;
        if (!parent || parent.removed || !inCopy(parent) || !editTarget(parent)) throw new Error("Choose an editable frame");
        node = node.clone();
        parent.appendChild(node);
      }
      if (edit.text !== undefined) {
        const replacement = substitutions.get(textFonts.get(edit.node));
        if (replacement) node.fontName = replacement;
        node.characters = edit.text;
      }
      if (edit.properties) node.setProperties(edit.properties);
      if (edit.visible !== undefined) node.visible = edit.visible;
      if (edit.width !== undefined || edit.height !== undefined) node.resize(edit.width ?? node.width, edit.height ?? node.height);
      if (node !== copy) {
        if (edit.x !== undefined) node.x = edit.x;
        if (edit.y !== undefined) node.y = edit.y;
      }
      changed.push({ source: edit.node, id: node.id, name: node.name, width: node.width, height: node.height });
    }
    const r = bounds(copy);
    if (r[0] < right + gap && (!editingCopy || occupied.some(o => r[0] < o[2]+gap && r[2] > o[0]-gap && r[1] < o[3]+gap && r[3] > o[1]-gap))) copy.x += Math.ceil(right + gap - r[0]);
    const result = bounds(copy);
    if (copy.parent?.id !== page || occupied.some(o => result[0] < o[2] + gap && result[2] > o[0] - gap && result[1] < o[3] + gap && result[3] > o[1] - gap)) {
      throw new Error("No clear area for the completed frame");
    }
    if (before !== signature(destination.children.filter(n => n.id !== copy.id)) ||
        (section && (!stillOnPage() || sectionBefore !== signature(section.children)))) {
      throw new Error("Existing page layout changed. Review before retrying.");
    }
    const label = identifier && !plan.name.includes(identifier) ? identifier + " · " : "";
    copy.name = label + plan.name + " · " + marker;
    return { reused: false, substitutedFonts: Array.from(substitutions.values()), createdNodeIds: [copy.id, ...copy.findAll(() => true).map(n => n.id)].filter(id => !editingCopy || !layers.has(id)), mutatedNodeIds: [copy.id, ...changed.map(c => c.id)], x: copy.x, y: copy.y, protectedCount: original.length, id: copy.id, page, url: link(copy.id), source: source.id, changed, width: copy.width, height: copy.height };
  } catch (error) {
    if (!editingCopy && !copy.removed) copy.remove();
    throw error;
  }
}
