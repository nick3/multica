// Do not invoke the cloning path for a targeted review correction.
async function alignLabel({ page, frame, marker, label }) {
  const p = await figma.getNodeByIdAsync(page);
  if (!p || p.type !== "PAGE") throw Error("Unknown page");
  await figma.setCurrentPageAsync(p);
  const f = await figma.getNodeByIdAsync(frame);
  const t = await figma.getNodeByIdAsync(label.Node);
  if (!f || f.type !== "FRAME" || !t || t.type !== "TEXT") throw Error("Missing copy or label");
  function current() {
    return !t.removed && !f.removed && f.parent?.id === page && f.name.endsWith(marker) &&
      t.parent?.id === frame && t.characters === label.Text && t.fontSize === label.FontSize &&
      t.x === label.X && t.y === label.Y && t.width === label.Width && t.height === label.Height &&
      t.textAutoResize === "NONE" && t.textAlignHorizontal === "CENTER" && f.layoutMode === "NONE";
  }
  if (!current()) throw Error("Review target changed");
  for (const font of t.getRangeAllFontNames(0, t.characters.length)) await figma.loadFontAsync(font);
  if (!current()) throw Error("Review target changed while loading fonts");
  const right = label.X + label.Width;
  try {
    t.resize(label.NewWidth, label.Height);
    t.x = right - label.NewWidth;
    t.textAlignHorizontal = "RIGHT";
    if (t.x + t.width !== right || t.y !== label.Y || t.height !== label.Height ||
        t.characters !== label.Text || t.fontSize !== label.FontSize || t.textAlignHorizontal !== "RIGHT") {
      throw Error("Correction did not preserve the original baseline");
    }
    return { mutatedNodeIds: [t.id], x: t.x, y: t.y, width: t.width, height: t.height, align: t.textAlignHorizontal };
  } catch (err) {
    t.resize(label.Width, label.Height);
    t.x = label.X;
    t.textAlignHorizontal = "CENTER";
    throw err;
  }
}
