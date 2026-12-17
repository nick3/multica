"use client";

import { useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useFeatureEnabled } from "@multica/core/config";
import type { Issue } from "@multica/core/types";
import { changeWriteback, writebackOptions, type WritebackState } from "@multica/core/workbench";
import { Button } from "@multica/ui/components/ui/button";
import { Input } from "@multica/ui/components/ui/input";
import { Textarea } from "@multica/ui/components/ui/textarea";
import { useT } from "../i18n";

type Draft = NonNullable<WritebackState["proposal"]>;
type Props = { issue: Issue; user: string };

export function YunxiaoWriteback({ issue, user }: Props) {
  const enabled = useFeatureEnabled("workbench_yunxiao_writeback");
  const options = writebackOptions(issue.workspace_id, user, issue.id);
  const { data, isError } = useQuery({ ...options, enabled, retry: false });
  const { t } = useT("layout");
  if (!enabled) return null;
  if (isError) return <p className="text-label text-warning">{t(($) => $.workbench.yxSync.error)}</p>;
  if (!data) return null;
  return <Panel key={data.rev} issue={issue} user={user} data={data} />;
}

function Panel({ issue, user, data }: Props & { data: WritebackState }) {
  const { t } = useT("layout");
  const client = useQueryClient();
  const [edit, setEdit] = useState<Draft | null>(null);
  const [preview, setPreview] = useState(false);
  const action = useMutation({
    mutationFn: (op: string) => changeWriteback(issue.id, data, op, op === "save" ? edit : undefined),
    retry: false,
    networkMode: "always",
    onSettled: () => client.invalidateQueries({ queryKey: writebackOptions(issue.workspace_id, user, issue.id).queryKey }),
  });
  const busy = action.isPending;
  const kinds = {
    delivery: t(($) => $.workbench.yxSync.delivery),
    comment: t(($) => $.workbench.yxSync.comment),
    description: t(($) => $.workbench.yxSync.description),
    status: t(($) => $.workbench.yxSync.status),
  };
  const show = (d: Draft) => <div className="space-y-1 break-words text-body">
    <strong>{kinds[d.kind]}</strong>
    <p className="whitespace-pre-wrap">{d.text}</p>
    {d.figma && <p>{d.figma}</p>}
    {d.screenshot && <p>{data.images?.find((i) => i.id === d.screenshot)?.name ?? d.screenshot}</p>}
  </div>;
  const empty: Draft = { kind: "delivery", text: "", figma: "", screenshot: "" };
  const sending = (d: Draft) => d.kind === "delivery" ? t(($) => $.workbench.yxSync.stage) : t(($) => $.workbench.yxSync.send);
  return <section className="my-3 space-y-2 rounded-card border p-3 text-label">
    <h3 className="font-semibold">{t(($) => $.workbench.yxSync.heading)}</h3>
    <p className="text-muted-foreground">{t(($) => $.workbench.yxSync.policy)}</p>
    {data.start === "sent" && <p>{t(($) => $.workbench.yxSync.started)}</p>}
    {data.result === "sent" && <p>{t(($) => $.workbench.yxSync.sent)}</p>}
    {data.last && <p>{t(($) => $.workbench.yxSync.applied)} {data.last}</p>}
    {(data.error || action.isError) && <p role="alert" className="text-warning">{t(($) => $.workbench.yxSync.error)} {data.error}</p>}
    {data.delivery && !data.result && show(data.delivery)}
    {data.proposal && !edit && <>
      <strong>{t(($) => $.workbench.yxSync.pending)}</strong>
      {show(data.proposal)}
      <Button size="sm" disabled={busy} onClick={() => action.mutate("confirm")}>{sending(data.proposal)}</Button>
      <Button size="sm" variant="outline" disabled={busy} onClick={() => action.mutate("discard")}>{t(($) => $.workbench.yxSync.discard)}</Button>
    </>}
    {!edit && <div className="flex flex-wrap gap-2">
      <Button size="sm" variant="outline" disabled={busy} onClick={() => setEdit(data.proposal ?? data.delivery ?? empty)}>{t(($) => $.workbench.yxSync.edit)}</Button>
      {data.delivery && !data.result && <Button size="sm" variant="outline" disabled={busy} onClick={() => action.mutate("clear")}>{t(($) => $.workbench.yxSync.clear)}</Button>}
    </div>}
    {edit && (preview ? <>
      {show(edit)}
      <Button size="sm" disabled={busy} onClick={() => action.mutate("save")}>{sending(edit)}</Button>
      <Button size="sm" disabled={busy} variant="outline" onClick={() => setPreview(false)}>{t(($) => $.workbench.yxSync.edit)}</Button>
    </> : <div className="space-y-2">
      <select className="h-8 w-full rounded-input border bg-background px-2" value={edit.kind} aria-label={t(($) => $.workbench.yxSync.heading)}
        onChange={(e) => { const kind = Object.keys(kinds).find((k): k is Draft["kind"] => k === e.target.value); if (kind) setEdit({ ...empty, kind }); }}>
        {Object.entries(kinds).map(([k, v]) => <option key={k} value={k}>{v}</option>)}
      </select>
      <Textarea aria-label={kinds[edit.kind]} placeholder={kinds[edit.kind]} value={edit.text} onChange={(e) => setEdit({ ...edit, text: e.target.value })} />
      {(edit.kind === "delivery" || edit.kind === "comment") && <>
        <Input placeholder="https://www.figma.com/design/...?...node-id=..." aria-label={t(($) => $.workbench.draftLink)} value={edit.figma} onChange={(e) => setEdit({ ...edit, figma: e.target.value })} />
        <select className="h-8 w-full rounded-input border bg-background px-2" value={edit.screenshot} aria-label={t(($) => $.workbench.yxSync.image)}
          onChange={(e) => setEdit({ ...edit, screenshot: e.target.value })}>
          <option value="">{t(($) => $.workbench.yxSync.image)}</option>
          {data.images?.map((i) => <option key={i.id} value={i.id}>{i.name}</option>)}
        </select>
      </>}
      <Button size="sm" disabled={!edit.text.trim()} onClick={() => setPreview(true)}>{t(($) => $.workbench.yxSync.preview)}</Button>
      <Button size="sm" variant="outline" onClick={() => setEdit(null)}>{t(($) => $.workbench.yxSync.cancel)}</Button>
    </div>)}
  </section>;
}
