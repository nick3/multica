import { z } from "zod";
import { parseWithFallback } from "../api/schema";

const text = z
  .string()
  .nullish()
  .transform((value) => value ?? "")
  .catch("");
const number = z
  .number()
  .int()
  .nullish()
  .transform((value) => value ?? 0)
  .catch(0);
const yes = z.boolean().catch(false);
const card = z.object({
  id: z.uuid(),
  identifier: z.string().min(1),
  title: z.string(),
  priority: text,
  project_id: text,
  parent_id: text,
  assignee_type: text,
  assignee_id: text,
  mine: yes,
  status: z.string().min(1),
  category: z.enum(["unstarted", "started", "done", "closed"]).catch("started"),
  question_id: text,
  question: text,
  run_status: text,
  waiting_draft: yes,
  source: text,
  source_hash: text,
  space_name: text,
  product_scope: text,
  product_note: z
    .object({ lesson: z.string().min(1), pending: text })
    .nullish()
    .catch(null),
  product_parent: text,
  collaboration: text,
  collaboration_version: number,
  turn_project: text,
  participants: z.array(z.uuid()).catch([]),
  needs_product: yes,
  revision: number,
  version: number,
  observed: number,
  availability: z.enum(["open", "closed", "missing"]).catch("open"),
  updated_at: text,
});
const project = z.object({
  id: z.uuid(),
  title: z.string(),
  lead_id: text,
  lead_type: text,
  workflow_id: text,
  product: yes,
});
const agent = z.object({
  id: z.uuid(),
  name: z.string(),
  status: text,
  online: yes,
  connections: number,
  running: number,
  queued: number,
  max_concurrent_tasks: number,
});
const automation = z.object({
  id: z.uuid(),
  title: z.string(),
  status: text,
  assignee_id: text,
  intake: yes,
  last_run_at: text,
  last_status: text,
  next_run_at: text,
});
export const boardSchema = z.object({
  auto_dispatch: yes,
  cards: z.array(card),
  projects: z.array(project),
  agents: z.array(agent).default([]),
  automations: z.array(automation).default([]),
  folders: z
    .array(z.object({ id: z.uuid(), title: z.string(), home_id: z.uuid().nullish().catch(null) }))
    .default([]),
});
const scopeSchema = z.object({
  project_id: z.uuid(),
  version: z.number().int().positive(),
  edition: z.enum(["standard", "school"]),
  school: text,
  reason: z.string().min(1),
  file: text,
  page: text,
  frame: text,
});

// Issue metadata is a flat map of primitives. The scope snapshot is stored
// as one string so all participants see the same edition and baseline.
export function productScope(card: WorkbenchCard) {
  if (!card.product_scope || card.observed > card.version) return null;
  try {
    const result = scopeSchema.safeParse(JSON.parse(card.product_scope));
    if (!result.success) return null;
    const scope = result.data;
    if (scope.project_id !== card.project_id || scope.version !== card.version) return null;
    if ((scope.edition === "school") !== Boolean(scope.school)) return null;
    return scope;
  } catch {
    return null;
  }
}

const contribution = z.object({
  agent_id: z.uuid(),
  rounds: number,
  position: text,
  work: text,
});
export const collaborationSchema = z.object({
  id: z.uuid(),
  root_id: z.uuid(),
  version: z.number().int().positive(),
  revision: z.number().int().positive(),
  paused: z.boolean().catch(true),
  discussion: z.object({
    version: z.number().int().positive(),
    thread: z.uuid(),
    lead: z.uuid(),
    turn: text,
    phase: text,
    members: z.record(z.uuid(), contribution),
    consensus: text,
    dependencies: text,
    acceptance: text,
    dispute: text,
    decision: text,
    report: text,
  }),
  messages: z.array(z.object({
    id: z.uuid(),
    author_id: z.uuid(),
    author_type: text,
    action: text,
    content: z.string(),
    created_at: text,
  })),
  tasks: z.array(z.object({
    id: z.uuid(),
    identifier: z.string().min(1),
    title: text,
    project_id: z.uuid(),
    status: text,
    delivery: text,
  })),
});
export const restartSchema = z.object({ acknowledged: z.literal(true), resumed: z.boolean() });
export const decisionSchema = z.object({
  acknowledged: z.literal(true),
  phase: z.literal("decided"),
  trigger_outcomes: z.array(z.object({ status: text })).catch([]),
});
export type Collaboration = z.infer<typeof collaborationSchema>;

export const accessSchema = z.object({ enabled: yes });
export const dispatchSchema = z.object({ enabled: z.boolean() });
export const ackSchema = z.object({ acknowledged: yes });
export const handoffSchema = z.object({
  id: z.uuid(),
  status: z.string(),
  assignee_id: text,
  run_outcome: z.object({ status: text }).nullish().catch(null),
});
export type WorkbenchCard = z.infer<typeof card>;
export type WorkbenchAgent = z.infer<typeof agent>;
export type WorkbenchBoard = z.infer<typeof boardSchema>;

export function parseWorkbench<T>(raw: unknown, schema: z.ZodType<T>, endpoint: string) {
  return parseWithFallback<T | null>(raw, schema, null, { endpoint });
}

export const yunxiaoUserSchema = z.object({ id: z.string().min(1), name: text });
export const yunxiaoSchema = z.object({
  mode: z.enum(["codex", "token", "paused", "error"]).catch("error"),
  available: z.boolean().catch(false),
  organization: z.string().min(1),
  user: yunxiaoUserSchema.nullish().catch(null),
});

export const ownerPasswordSchema = z.object({
  configured: z.boolean().catch(false),
  verified: z.boolean().catch(false),
});

const writebackDraft = z.object({
  kind: z.enum(["delivery", "status", "description", "comment"]),
  text: z.string(),
  figma: text,
  screenshot: text,
});
export const writebackSchema = z.object({
  version: z.number().int().positive(),
  rev: z.string().min(1),
  start: text,
  result: text,
  last: text,
  error: text,
  proposal: writebackDraft.nullish(),
  delivery: writebackDraft.nullish(),
  images: z.array(z.object({ id: z.uuid(), name: z.string() })).nullish(),
});
