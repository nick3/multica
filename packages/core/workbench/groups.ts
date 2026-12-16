import { productScope, type WorkbenchAgent, type WorkbenchBoard, type WorkbenchCard } from "./schemas";

export const lanes = ["inbox", "doing", "blocked", "waiting", "done"] as const;
export type WorkbenchLane = (typeof lanes)[number];
export function versionChanged(card: WorkbenchCard) {
  return !!card.source && card.observed > card.version;
}

function classify(item: WorkbenchCard, agent?: WorkbenchAgent) {
  if (versionChanged(item)) return "changedSource";
  if (item.category === "done" || item.category === "closed") return "done";
  if (item.availability === "missing") return "sourceMissing";
  if (item.availability === "closed") return "sourceClosed";
  if (item.needs_product) return "chooseProduct";
  if (item.collaboration && item.collaboration_version < item.version) return "reviewUpdate";
  if (item.collaboration === "decision") return "dispute";
  if (item.question_id || item.question) return "question";
  if (item.status === "in_review" && (item.mine || !item.assignee_id)) return "acceptance";
  if (item.mine) return "assigned";
  if (item.status === "blocked") return "blocked";
  if (item.status === "backlog" || (!item.assignee_id && item.category === "unstarted")) return "inbox";
  if (!item.assignee_id) return "unassigned";
  if (item.run_status === "failed" || item.run_status === "cancelled") return "runFailed";
  if (item.run_status === "waiting_local_directory") return "directory";
  if (agent && !agent.online) return "disconnected";
  if (item.run_status === "running" || item.run_status === "dispatched") return "running";
  if (item.run_status === "queued" || item.run_status === "deferred") return "queued";
  return "doing";
}

type Reason = ReturnType<typeof classify>;
const reasonLanes: Record<Reason, WorkbenchLane> = {
  changedSource: "waiting",
  sourceMissing: "waiting",
  sourceClosed: "waiting",
  dispute: "waiting",
  reviewUpdate: "waiting",
  question: "waiting",
  chooseProduct: "waiting",
  acceptance: "waiting",
  assigned: "waiting",
  unassigned: "blocked",
  blocked: "blocked",
  runFailed: "blocked",
  directory: "blocked",
  disconnected: "blocked",
  inbox: "inbox",
  queued: "doing",
  running: "doing",
  doing: "doing",
  done: "done",
};
const rank: Record<WorkbenchLane, number> = { waiting: 0, blocked: 1, doing: 2, inbox: 3, done: 4 };

export interface WorkGroup {
  root: WorkbenchCard;
  children: WorkbenchCard[];
  current: WorkbenchCard;
  lane: WorkbenchLane;
  reason: Reason;
  project: string;
  person: string;
  updated: string;
  search: string;
}

// A design subtask can be several levels below the original request. Keep
// one board card and surface the most urgent open handoff on it. A missing
// (invisible) parent starts a new group. Malformed cycles must not hang the UI.
export function groupWork(board: WorkbenchBoard) {
  const byId = new Map(board.cards.map((row) => [row.id, row]));
  const team = new Map(board.agents.map((row) => [row.id, row]));
  const projects = new Map(board.projects.map((row) => [row.id, row.title]));
  const grouped = new Map<string, WorkbenchCard[]>();
  const roots = new Map<string, string>();
  for (const row of board.cards) {
    let root = row;
    const seen = new Set<string>();
    while (root.parent_id && !roots.has(root.id)) {
      if (seen.has(root.id)) break;
      seen.add(root.id);
      const parent = byId.get(root.parent_id);
      if (!parent) break;
      root = parent;
    }
    const key = roots.get(root.id) ?? root.id;
    roots.set(row.id, key);
    for (const id of seen) roots.set(id, key);
    const rows = grouped.get(key) ?? [];
    rows.push(row);
    grouped.set(key, rows);
  }
  const groups: WorkGroup[] = [];
  for (const [key, rows] of grouped) {
    const root = byId.get(key);
    if (!root) continue;
    const children = rows.filter((item) => {
      if (item.id === key) return false;
      const branch = item.product_parent ? item : byId.get(item.parent_id);
      return !branch?.product_parent || branch.version === root.version;
    });
    const agent = (item: WorkbenchCard) => {
      const turn = board.projects.find((p) => p.id === item.turn_project);
      return item.assignee_type === "agent" ? team.get(turn?.lead_id || item.assignee_id) : undefined;
    };
    const reasonOf = (item: WorkbenchCard) => classify(item, agent(item));
    let current = root;
    let reason: Reason = reasonOf(root);
    for (const child of children) {
      const next = reasonOf(child);
      const childRank = rank[reasonLanes[next]];
      const currentRank = rank[reasonLanes[reason]];
      if (
        childRank < currentRank ||
        (childRank === currentRank && current === root && reasonLanes[reason] === "doing")
      ) {
        current = child;
        reason = next;
      }
    }
    if (root.category === "closed" && reason === "done") continue;
    const project = [root.project_id, ...root.participants.filter((id) => id !== root.project_id)]
      .map((id) => projects.get(id))
      .filter(Boolean)
      .join(" · ");
    const person = agent(current)?.name ?? "";
    const search = [root, ...children]
      .flatMap((item) => [
        item.identifier,
        item.title,
        item.question,
        item.space_name,
        productScope(item)?.school,
        agent(item)?.name,
        projects.get(item.project_id),
        ...item.participants.map((id) => projects.get(id)),
      ])
      .join(" ")
      .toLowerCase();
    groups.push({
      root,
      children,
      current,
      reason,
      lane: reasonLanes[reason],
      project,
      person,
      updated: rows[0]?.updated_at ?? root.updated_at,
      search,
    });
  }
  return groups;
}

export function filterWork(groups: WorkGroup[], project: string, search: string) {
  const term = search.trim().toLowerCase();
  return groups.filter(({ root, search }) => {
    const matches =
      project === "collaboration"
        ? Boolean(root.collaboration)
        : !project || root.project_id === project || root.participants.includes(project);
    return matches && (!term || search.includes(term));
  });
}
