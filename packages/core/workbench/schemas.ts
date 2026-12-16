import { z } from "zod";
import { parseWithFallback } from "../api/schema";

const key = z.string().regex(/^[a-f0-9]{64}$/);
const code = z.string().regex(/^[A-Z0-9]+-\d+$/);
const text = z
  .string()
  .nullish()
  .transform((value) => value ?? "");
const strings = z.array(z.string()).catch([]);
const yes = z.boolean().catch(false);
const screen = z
  .string()
  .regex(/^\/screens\/[0-4]\/[a-f0-9]{64}\.png$/)
  .nullish()
  .catch(null);
const figma = z.url().refine((value) => new URL(value).origin === "https://www.figma.com");
const thread = z.uuid().nullish().catch(null);
export const lanes = ["inbox", "doing", "blocked", "waiting", "done"] as const;
const card = z.object({
  key,
  projectKey: key,
  code,
  title: z.string(),
  project: z.string(),
  lane: z.enum([...lanes, "stopped"]).catch("blocked"),
  label: text,
  state: text,
  cloud: text,
  updated: text,
  question: text,
  issue: text,
  summary: text,
  edition: z.string(),
  rev: key,
  active: yes,
  starred: yes,
  needs: yes,
  canReply: yes,
  canRetry: yes,
  canAccept: yes,
  canReopen: yes,
  reviewed: yes,
  gap: yes,
  pilot: yes,
  hasDesign: yes,
  cover: screen,
  delivery: text,
  deliveryId: z.number().nullish(),
  flag: z.object({ text }).nullish(),
  turns: z.number().catch(0),
  schools: strings,
  links: strings,
});
const project = z.object({ key, name: z.string(), last: text, error: text, stale: yes });
const issue = z.object({ id: z.uuid(), identifier: z.string(), projectId: z.uuid() });
export const boardSchema = z.object({
  snapshot: z.object({
    cards: z.array(card),
    projects: z.array(project),
    testPassed: yes,
    syncing: yes,
    sending: yes,
    deliveryCount: z.number().catch(0),
    standalone: z.number().catch(0),
  }),
  native: z
    .object({
      synced: text,
      refs: z.record(key, issue),
      projects: z.record(key, z.uuid()),
    })
    .nullish()
    .catch(null),
});
const activity = z.object({
  time: text,
  code: text,
  kind: text,
  edition: text,
  thread,
  label: text,
  detail: text,
});
export const historySchema = z.object({
  events: z.array(activity).catch([]),
  polls: z
    .array(
      z.object({
        project: text,
        start: text,
        end: text,
        count: z.number().nullish(),
        active: z.number().nullish(),
        error: text,
        compared: yes,
      }),
    )
    .catch([]),
});
// Never enable an approval based on a partial preview or a translated status.
export const publicationSchema = z.object({
  id: z.number().int().positive(),
  code,
  kind: z.string(),
  signature: key,
  title: z.string().min(1),
  project: z.string().min(1),
  edition: z.string().min(1),
  body: z.string().min(1),
  actor: z.string().min(1),
  cloud: z.string(),
  status: z.string(),
  links: z.array(z.object({ name: z.string(), url: figma })),
  created: text,
  approved: text,
  started: text,
  updated: text,
  problem: text,
  comment_id: z.union([z.string(), z.number()]).nullish(),
  verified: yes,
  canApprove: yes,
  canWithdraw: yes,
  canCheck: yes,
  busy: yes,
});
export const deliverySchema = z.object({
  tested: yes,
  sample: text,
  entries: z.array(publicationSchema),
});
const frame = z.object({
  name: z.string(),
  url: figma,
  source: figma,
  image: screen,
  original: screen,
  selected: yes,
});
export const detailSchema = z.object({
  card,
  feedback: text,
  testPassed: yes,
  publication: publicationSchema.nullish(),
  events: z.array(activity).catch([]),
  plan: z.object({
    summary: text,
    recommendation: text,
    choices: strings,
    requirements: strings,
    assumptions: strings,
    layout: strings,
    checks: strings,
    preview: text,
  }),
  review: z.object({ summary: text, checked: strings, problems: strings, decision: text }),
  resources: z.object({
    boards: z.array(frame).default([]),
    prototype: figma.nullish().catch(null),
    description: text,
    attachments: z.number().catch(0),
    docs: strings,
    related: z.array(z.object({ code, title: text, via: text })).catch([]),
    figma: z.array(figma).catch([]),
    history: z.array(z.uuid()).catch([]),
    previous: z.object({ edition: text, summary: text, choices: strings, showingDesign: yes }).nullish(),
  }),
});
export const documentSchema = z.object({ content: z.string() });
export const accessSchema = z.object({ enabled: yes });
export const appliedSchema = z.object({ ok: z.literal(true) });

export type WorkbenchBoard = z.infer<typeof boardSchema>;
export type WorkbenchCard = z.infer<typeof card>;
export type WorkbenchDetail = z.infer<typeof detailSchema>;
export type WorkbenchDelivery = z.infer<typeof publicationSchema>;
export type WorkbenchActivity = z.infer<typeof activity>;
export type WorkbenchLane = WorkbenchCard["lane"];

export function parseWorkbench<T>(raw: unknown, schema: z.ZodType<T>, endpoint: string) {
  return parseWithFallback<T | null>(raw, schema, null, { endpoint });
}
