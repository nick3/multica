import { queryOptions } from "@tanstack/react-query";
import type { z } from "zod";
import { api } from "../api";
import {
  accessSchema,
  ownerPasswordSchema,
  writebackSchema,
  yunxiaoUserSchema,
  yunxiaoSchema,
  ackSchema,
  boardSchema,
  collaborationSchema,
  decisionSchema,
  restartSchema,
  dispatchSchema,
  handoffSchema,
  parseWorkbench,
  type WorkbenchCard,
} from "./schemas";
export { productScope } from "./schemas";
export type { Collaboration, WorkbenchBoard, WorkbenchCard, WorkbenchAgent } from "./schemas";
export { lanes, groupWork, filterWork, versionChanged, type WorkbenchLane, type WorkGroup } from "./groups";

export const workbenchKeys = (wsId: string) => ["workbench", wsId] as const;

function readOptions<T>(wsId: string, userId: string, path: string, schema: z.ZodType<T>) {
  return queryOptions({
    queryKey: [...workbenchKeys(wsId), userId, path],
    queryFn: async ({ signal }) => {
      const raw = await api.request(`/api/workbench/${path}`, { signal });
      const result = parseWorkbench(raw, schema, path);
      if (!result) throw new Error("Incomplete workbench response");
      return result;
    },
    staleTime: path === "access" ? 60_000 : 4_000,
    retry: 1,
  });
}

export const workbenchAccessOptions = (wsId: string, userId: string) =>
  readOptions(wsId, userId, "access", accessSchema);
export const workbenchBoardOptions = (wsId: string, userId: string) =>
  readOptions(wsId, userId, "board", boardSchema);

export const collaborationOptions = (wsId: string, userId: string, id: string) =>
  readOptions(wsId, userId, "collaboration?id=" + encodeURIComponent(id), collaborationSchema);

export async function restartCollaboration(item: WorkbenchCard) {
  const raw = await api.request("/api/workbench/collaboration", {
    method: "POST",
    headers: { "X-Workbench-Request": "1" },
    body: JSON.stringify({ id: item.id, revision: item.revision, version: item.version, action: "restart" }),
  });
  const result = parseWorkbench(raw, restartSchema, "collaboration");
  if (!result) throw new Error("Unconfirmed restart");
  return result.resumed;
}

export async function decideCollaboration(input: {
  id: string;
  revision: number;
  version: number;
  message: string;
}) {
  const raw = await api.request("/api/workbench/collaboration", {
    method: "POST",
    headers: { "X-Workbench-Request": "1" },
    body: JSON.stringify({ ...input, action: "decide" }),
  });
  const result = parseWorkbench(raw, decisionSchema, "collaboration");
  if (!result) throw new Error("Unconfirmed decision");
  return result.trigger_outcomes.some((o) => ["queued", "deferred", "coalesced"].includes(o.status));
}

export async function setDispatch(input: { pilot: string; enabled: boolean }) {
  const raw = await api.request("/api/workbench/dispatch", {
    method: "POST",
    headers: { "X-Workbench-Request": "1" },
    body: JSON.stringify({ autopilot_id: input.pilot, enabled: input.enabled }),
  });
  const result = parseWorkbench(raw, dispatchSchema, "dispatch");
  if (result?.enabled !== input.enabled) throw new Error("Unconfirmed dispatch change");
}

export async function setDraftPage(input: { id: string; revision: number; link: string; scope?: string; same_page?: boolean }) {
  const raw = await api.request("/api/workbench/draft", {
    method: "POST",
    headers: { "X-Workbench-Request": "1" },
    body: JSON.stringify(input),
  });
  if (!parseWorkbench(raw, ackSchema, "draft")?.acknowledged) throw new Error("Unconfirmed draft page");
}

export async function acknowledgeSource(item: WorkbenchCard) {
  const raw = await api.request("/api/workbench/acknowledge", {
    method: "POST",
    headers: { "X-Workbench-Request": "1" },
    body: JSON.stringify({ id: item.id, revision: item.revision, version: item.observed }),
  });
  const result = parseWorkbench(raw, ackSchema, "acknowledge");
  if (!result?.acknowledged) throw new Error("Unconfirmed version");
}

// A single native issue write preserves the owner's answer in the description
// history and enters the next workflow step at the exact revision they saw.
export async function handoffRequest(input: {
  id: string;
  revision: number;
  leadId: string;
  projectId?: string;
  status: "in_progress" | "done";
  note?: string;
  description?: string;
}) {
  const { id, revision, leadId, status, note, description } = input;
  const raw = await api.request(`/api/issues/${id}`, {
    method: "PUT",
    headers: { "X-Workbench-Request": "1" },
    body: JSON.stringify({
      status,
      expected_revision: revision,
      handoff_note: note,
      description,
      project_id: input.projectId,
      enter_workflow_step: !!input.projectId,
    }),
  });
  const result = parseWorkbench(raw, handoffSchema, "handoff");
  if (result?.id !== id || result.status !== status) throw new Error("Unconfirmed handoff");
  if (status === "done") return "accepted";
  if (
    result.assignee_id !== leadId ||
    !["queued", "deferred", "coalesced"].includes(result.run_outcome?.status ?? "")
  ) {
    return "checkDispatch";
  }
  return "handedOff";
}

export const yunxiaoOptions = (wsId: string, userId: string) =>
  readOptions(wsId, userId, "yunxiao", yunxiaoSchema);

export type YunxiaoUser = z.infer<typeof yunxiaoUserSchema>;
export type YunxiaoAction = "probe" | "token" | "paused" | "codex";

export async function configureYunxiao(action: YunxiaoAction, token?: string, account?: string) {
  const raw = await api.request("/api/workbench/yunxiao", {
    method: "POST",
    headers: { "X-Workbench-Request": "1" },
    body: JSON.stringify({ action, token, account }),
  });
  if (action === "probe") {
    const user = parseWorkbench(raw, yunxiaoUserSchema, "yunxiao");
    if (!user) throw new Error("Invalid account");
    return user;
  }
  if (!parseWorkbench(raw, ackSchema, "yunxiao")?.acknowledged) {
    throw new Error("Unconfirmed account change");
  }
  return null;
}

export const ownerPasswordOptions = (wsId: string, userId: string) =>
  readOptions(wsId, userId, "password", ownerPasswordSchema);

export async function saveOwnerPassword(password: string, current: string) {
  const raw = await api.request("/api/workbench/password", {
    method: "POST",
    headers: { "X-Workbench-Request": "1" },
    body: JSON.stringify({ current, password }),
  });
  if (!parseWorkbench(raw, ackSchema, "password")?.acknowledged) {
    throw new Error("Unconfirmed password change");
  }
}

export const writebackOptions = (ws: string, user: string, issue: string) =>
  readOptions(ws, user, "yunxiao/writeback?issue=" + encodeURIComponent(issue), writebackSchema);

export type WritebackState = z.infer<typeof writebackSchema>;
export async function changeWriteback(issue: string, state: WritebackState, action: string, draft?: WritebackState["proposal"]) {
  const raw = await api.request("/api/workbench/yunxiao/writeback", {
    method: "POST",
    headers: { "X-Workbench-Request": "1" },
    body: JSON.stringify({ issue, version: state.version, rev: state.rev, action, draft }),
  });
  if (!parseWorkbench(raw, ackSchema, "writeback")?.acknowledged) throw new Error("Writeback not confirmed");
}
