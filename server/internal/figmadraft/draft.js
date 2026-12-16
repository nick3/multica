// The controller supplies a JSON plan, never an executable expression.
async function createDraft({ page, sourcePage, key, plan }) {
  const destination = await figma.getNodeByIdAsync(page);
  if (!destination || destination.type !== "PAGE") throw new Error("Select a draft page");
  await figma.setCurrentPageAsync(destination);
  const marker = "Multica · " + key;
  const previous = destination.children.filter(node => node.name.endsWith(marker));
  if (previous.length > 1) throw new Error("Review multiple existing drafts");
  const link = id => "https://www.figma.com/design/" + plan.file + "/?node-id=" + id.replace(":", "-");
  const existing = previous[0];
  if (existing) {
    if (existing.type !== "FRAME" || existing.name.startsWith("[pending]")) {
      throw new Error("Inspect the incomplete draft before retrying");
    }
    return { reused: true, page, id: existing.id, url: link(existing.id) };
  }
  const source = await figma.getNodeByIdAsync(plan.node);
  if (!source || source.type !== "FRAME" || source.parent?.type !== "PAGE") {
    throw new Error("Choose a top-level source frame");
  }
  if (sourcePage && (source.parent.id !== sourcePage || sourcePage === page)) {
    throw new Error("Check the source page for this product edition");
  }
  const layers = new Map([[source.id, source]]);
  for (const layer of source.findAll(() => true)) layers.set(layer.id, layer);
  const fonts = new Map();
  for (const edit of plan.edits) {
    const layer = layers.get(edit.node);
    if (!layer) throw new Error("Unknown source layer: " + edit.node);
    if (edit.into && layers.get(edit.into)?.type !== "FRAME") throw new Error("Missing destination frame");
    if (edit.duplicate && layer === source) throw new Error("Duplicate a source child only");
    if (edit.properties && layer.type !== "INSTANCE") throw new Error("Expected an instance");
    if (edit.text !== undefined) {
      if (layer.type !== "TEXT") throw new Error("Expected editable text");
      const names = layer.characters.length ? layer.getRangeAllFontNames(0, layer.characters.length) : [layer.fontName];
      if (names.length !== 1 || names[0] === figma.mixed) throw new Error("Resolve mixed text styles first");
      for (const name of names) fonts.set(JSON.stringify(name), name);
    }
    if (edit.width <= 0 || edit.height <= 0) throw new Error("Use positive bounds");
  }
  await Promise.all(Array.from(fonts.values(), name => figma.loadFontAsync(name)));
  const right = destination.children.reduce((edge, node) => Math.max(edge, node.x + node.width), 0);
  const copy = source.clone();
  try {
    destination.appendChild(copy);
    copy.name = "[pending] " + marker;
    copy.x = right + 160;
    copy.y = 160;
    // Resolve by tree position before the first change. Verify type and name
    // at every level, including instance children with different cloned IDs.
    const copies = new Map();
    function match(original, clone) {
      if (!clone || original.type !== clone.type || (original !== source && original.name !== clone.name)) {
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
    match(source, copy);
    const changed = [];
    for (const edit of plan.edits) {
      let node = copies.get(edit.node);
      if (!node || node.removed) throw new Error("Recheck the source hierarchy");
      if (edit.duplicate) {
        const parent = edit.into ? copies.get(edit.into) : node.parent;
        if (!parent || parent.removed || parent.type !== "FRAME") throw new Error("Choose an editable frame");
        node = node.clone();
        parent.appendChild(node);
      }
      if (edit.text !== undefined) node.characters = edit.text;
      if (edit.properties) node.setProperties(edit.properties);
      if (edit.visible !== undefined) node.visible = edit.visible;
      if (edit.width !== undefined || edit.height !== undefined) node.resize(edit.width ?? node.width, edit.height ?? node.height);
      if (node !== copy) {
        if (edit.x !== undefined) node.x = edit.x;
        if (edit.y !== undefined) node.y = edit.y;
      }
      changed.push({ source: edit.node, id: node.id, name: node.name, width: node.width, height: node.height });
    }
    copy.name = plan.name + " · " + marker;
    return { reused: false, id: copy.id, page, url: link(copy.id), source: source.id, changed, width: copy.width, height: copy.height };
  } catch (error) {
    if (!copy.removed) copy.remove();
    throw error;
  }
}
