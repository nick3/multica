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
  source: text,
  source_hash: text,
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
  folders: z.array(z.object({ id: z.uuid(), title: z.string() })).default([]),
});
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
