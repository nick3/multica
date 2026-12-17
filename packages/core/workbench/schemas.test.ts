// @vitest-environment node
import { describe, it, expect } from "vitest";
import { boardSchema, collaborationSchema, decisionSchema, ownerPasswordSchema, parseWorkbench, productScope } from "./schemas";
import { groupWork, filterWork } from "./groups";

const id = (n: number) => "00000000-0000-4000-8000-" + String(n).padStart(12, "0");
const issue = (n: number, props: Record<string, unknown> = {}) => ({
  id: id(n),
  identifier: "TEST-" + n,
  title: "Task " + n,
  status: "in_progress",
  category: "started",
  assignee_type: "agent",
  assignee_id: id(500),
  ...props,
});
const board = (cards: unknown[]) =>
  boardSchema.parse({
    cards,
    projects: [{ id: id(400), title: "North" }, { id: id(401), title: "South" }],
    agents: [{ id: id(500), name: "Product", online: true }],
  });

describe("personal workbench", () => {
  it("does not enable password changes for malformed verification responses", () => {
    expect(parseWorkbench(null, ownerPasswordSchema, "password")).toBeNull();
    expect(parseWorkbench({ verified: "yes" }, ownerPasswordSchema, "password")).toEqual({
      configured: false,
      verified: false,
    });
  });
  it("separates the requesting school from the edition and flags unresolved routing", () => {
    const scope = { project_id: id(400), version: 2, edition: "standard", reason: "Shared controls" };
    const base = { version: 2, project_id: id(400), space_name: "School A" };
    const rows = groupWork(board([
      issue(1, { ...base, product_scope: JSON.stringify(scope) }),
      issue(2, { ...base, needs_product: true, status: "backlog" }),
      issue(3, { ...base, product_scope: "invalid" }),
      issue(4, { ...base, product_scope: JSON.stringify(scope), observed: 3 }),
      issue(5, { ...base, product_scope: JSON.stringify({ ...scope, edition: "school", school: "School B" }) }),
    ]));
    expect(filterWork(rows, "", "school a")).toHaveLength(5);
    expect(rows[1]).toMatchObject({ reason: "chooseProduct", lane: "waiting" });
    expect(rows.map((row) => productScope(row.root)?.edition)).toEqual([
      "standard", undefined, undefined, undefined, "school",
    ]);
    expect(filterWork(rows, "", "school b")).toHaveLength(1);
  });
  it("rejects incomplete snapshots and keeps unfamiliar status names", () => {
    expect(parseWorkbench({ projects: [] }, boardSchema, "board")).toBeNull();
    expect(parseWorkbench({ cards: [{}], projects: [] }, boardSchema, "board")).toBeNull();
    expect(groupWork(board([issue(1, { status: "new_custom_status", category: "future" })]))[0]?.lane).toBe(
      "doing",
    );
  });
  it("counts one root and links to the child that needs the owner", () => {
    const items = [
      issue(3, { parent_id: id(2), question_id: id(55), question: "Which region?" }),
      issue(2, { parent_id: id(1), run_status: "failed" }),
      issue(1, { project_id: id(400) }),
    ];
    const work = groupWork(board(items));
    expect(work).toHaveLength(1);
    expect(work[0]).toMatchObject({
      root: { id: id(1) },
      current: { id: id(3) },
      lane: "waiting",
      reason: "question",
    });
    expect(filterWork(work, id(400), "REGION")).toHaveLength(1);
    expect(filterWork(work, id(400), "test-2")).toHaveLength(1);
    expect(filterWork(work, id(401), "Product")).toHaveLength(0);
    expect(groupWork(board(items.slice(1)))[0]?.lane).toBe("blocked");
  });
  it("keeps blocked, cancelled, done and human handoffs distinct", () => {
    const data = board([
      issue(1, { status: "cancelled", category: "closed" }),
      issue(2, { status: "done", category: "done", run_status: "failed" }),
      issue(3, { status: "backlog", category: "unstarted" }),
      issue(4, { mine: true, assignee_type: "member", status: "in_review" }),
      issue(5, { run_status: "queued" }),
    ]);
    for (const agent of data.agents) agent.online = false;
    expect(groupWork(data).map((v) => v.reason)).toEqual(["done", "inbox", "acceptance", "disconnected"]);
  });
  it("surfaces a new source version even on a completed issue, without reopening it", () => {
    const data = board([
      issue(1, { source: "org/key", version: 8, observed: 10, category: "done", status: "done" }),
    ]);
    expect(groupWork(data)[0]?.reason).toBe("changedSource");
    for (const card of data.cards) card.version = 10;
    expect(groupWork(data)[0]?.lane).toBe("done");
  });
  it("asks for review of missing and closed sources without completing a local request", () => {
    const data = board([
      issue(1, { availability: "missing" }),
      issue(2, { availability: "closed" }),
      issue(3, { availability: "closed", category: "done" }),
    ]);
    expect(groupWork(data).map((group) => group.reason)).toEqual(["sourceMissing", "sourceClosed", "done"]);
  });
  it("keeps one card across product filters and drops expired assignments from current progress", () => {
    const data = board([
      issue(1, {
        source: "org/item", project_id: id(400), version: 2, collaboration: "decision",
        collaboration_version: 2, participants: [id(400), id(401)], question: "Which revision?",
      }),
      issue(2, { parent_id: id(1), product_parent: id(1), version: 1, status: "blocked" }),
      issue(3, { parent_id: id(2), question: "Expired question" }),
    ]);
    const groups = groupWork(data);
    expect(groups).toHaveLength(1);
    expect(groups[0]).toMatchObject({ reason: "dispute", lane: "waiting", children: [], project: "North · South" });
    expect(filterWork(groups, "collaboration", "revision")).toHaveLength(1);
    expect(filterWork(groups, "collaboration", "expired")).toHaveLength(0);
    expect(filterWork(groups, id(401), "")).toHaveLength(1);
    expect(filterWork(groups, id(402), "")).toHaveLength(0);
    data.cards[0]!.version++;
    expect(groupWork(data)[0]).toMatchObject({ reason: "reviewUpdate", lane: "waiting" });
  });
  it("rejects an incomplete discussion, an unrelated acknowledgement and unknown decision states", () => {
    expect(parseWorkbench({ discussion: {} }, collaborationSchema, "collaboration")).toBeNull();
    expect(parseWorkbench({ acknowledged: true }, decisionSchema, "collaboration")).toBeNull();
    expect(parseWorkbench({ acknowledged: true, phase: "future" }, decisionSchema, "collaboration")).toBeNull();
  });
  it("retains orphans and tolerates bad parent references", () => {
    const data = board([
      issue(1, { parent_id: id(2) }),
      issue(2, { parent_id: id(1) }),
      issue(3, { parent_id: id(50) }),
    ]);
    expect(groupWork(data)).toHaveLength(2);
  });
});
