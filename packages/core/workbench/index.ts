import { queryOptions } from "@tanstack/react-query";
import type { z } from "zod";
import { api } from "../api";
import { createDraftStore } from "../drafts/create-draft-store";
import {
  accessSchema,
  appliedSchema,
  boardSchema,
  deliverySchema,
  detailSchema,
  documentSchema,
  historySchema,
  parseWorkbench,
  publicationSchema,
} from "./schemas";

export { lanes } from "./schemas";
export type {
  WorkbenchActivity,
  WorkbenchBoard,
  WorkbenchCard,
  WorkbenchDelivery,
  WorkbenchDetail,
  WorkbenchLane,
} from "./schemas";

export const workbenchKeys = (wsId: string) => ["workbench", wsId] as const;

function readOptions<T>(
  wsId: string,
  path: string,
  schema: z.ZodType<T>,
  queryKey = [...workbenchKeys(wsId), path],
) {
  return queryOptions({
    queryKey,
    queryFn: async ({ signal }) => {
      const data = await api.request(`/api/workbench/${path}`, { signal });
      const value = parseWorkbench(data, schema, path);
      if (!value) throw new Error("Incomplete workbench response");
      return value;
    },
    staleTime: path === "access" ? 60_000 : 8_000,
    retry: 1,
  });
}

export function workbenchAccessOptions(wsId: string, userId: string) {
  return readOptions(wsId, "access", accessSchema, ["workbench-access", wsId, userId]);
}

export const workbenchBoardOptions = (wsId: string) => readOptions(wsId, "board", boardSchema);
export const workbenchHistoryOptions = (wsId: string) => readOptions(wsId, "history", historySchema);
export const workbenchDeliveryOptions = (wsId: string) => readOptions(wsId, "deliveries", deliverySchema);
export const workbenchDetailOptions = (wsId: string, code: string, revision: string) =>
  readOptions(wsId, `items/${encodeURIComponent(code)}`, detailSchema, [
    ...workbenchKeys(wsId),
    "item",
    code,
    revision,
  ]);
export const workbenchDocumentOptions = (wsId: string, code: string, index: number) =>
  readOptions(wsId, `items/${encodeURIComponent(code)}/docs/${index}`, documentSchema);

export function workbenchScreenOptions(wsId: string, path: string) {
  return queryOptions({
    queryKey: ["workbench-screen", wsId, path],
    queryFn: ({ signal }) => api.workbenchScreen(path, signal),
    staleTime: Infinity,
    retry: 1,
  });
}

export type CardChange = { code: string; rev: string } & (
  | { action: "reply" | "note" | "flag"; text: string }
  | { action: "star"; value: boolean }
  | { action: "retry" | "accept" | "reopen" | "resolve" }
);
export type DeliveryChange =
  | { action: "prepare"; code: string; kind: "test" }
  | { action: "prepare"; code: string; kind: "design"; edition: string }
  | { action: "approve" | "withdraw" | "check"; id: number; signature: string };

async function submit<T>(path: string, body: object, schema: z.ZodType<T>) {
  const data = await api.request(`/api/workbench/${path}`, {
    method: "POST",
    headers: { "X-Workbench-Request": "1" },
    body: JSON.stringify(body),
  });
  const value = parseWorkbench(data, schema, path);
  if (!value) throw new Error("Unconfirmed workbench action");
  return value;
}

export function changeWorkbenchCard({ code, ...body }: CardChange) {
  return submit(`items/${encodeURIComponent(code)}`, body, appliedSchema);
}

export function changeWorkbenchDelivery(body: DeliveryChange) {
  return submit("deliveries", body, publicationSchema);
}

// Preserve only the user's unsent review input. A new revision has a new key.
export const useReviewDrafts = createDraftStore<Record<string, string>>({
  storageKey: "workbench-review-drafts",
  emptyData: {},
  hasMeaningful: (data) => Object.values(data).some(Boolean),
});
