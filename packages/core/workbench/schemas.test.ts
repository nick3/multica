// @vitest-environment node
import { describe, expect, it } from "vitest";
import { boardSchema, detailSchema, parseWorkbench, publicationSchema } from "./schemas";

const key = "1".repeat(64);
const card = {
  key,
  projectKey: key,
  code: "DEMO-1",
  title: "Review",
  project: "Sample",
  edition: "v2.1",
  rev: key,
};
const preview = {
  id: 1,
  code: card.code,
  kind: "design",
  signature: key,
  title: card.title,
  project: card.project,
  edition: card.edition,
  body: "Review complete",
  actor: "Reviewer",
  cloud: "Open",
  status: "ready",
  links: [],
};

describe("workbench responses", () => {
  it("falls back safely for new lanes, missing privileges and invalid image paths", () => {
    const snapshot = { cards: [{ ...card, lane: "future", cover: "/private/image.png" }], projects: [] };
    const board = parseWorkbench({ snapshot }, boardSchema, "board");
    expect(board?.snapshot.cards[0]).toMatchObject({ lane: "blocked", canReply: false, cover: null });
    expect(parseWorkbench({ snapshot: { cards: [{}] } }, boardSchema, "board")).toBeNull();
  });

  it("requires a complete preview and explicit permissions", () => {
    expect(parseWorkbench(preview, publicationSchema, "deliveries")?.canApprove).toBe(false);
    for (const invalid of [
      { signature: "" },
      { body: "" },
      { actor: null },
      { links: [{ name: "Preview", url: "file:///preview" }] },
    ]) {
      expect(
        parseWorkbench({ ...preview, canApprove: true, ...invalid }, publicationSchema, "deliveries"),
      ).toBeNull();
    }
  });

  it("keeps partial reviews readable and rejects untrusted design links", () => {
    const detail = { card, plan: {}, review: {}, resources: { prototype: "javascript:void(0)" } };
    const value = parseWorkbench(detail, detailSchema, "detail");
    expect(value?.resources.prototype).toBeNull();
    expect(value?.plan.choices).toEqual([]);
    expect(parseWorkbench({ ...detail, card: null }, detailSchema, "detail")).toBeNull();
  });
});
