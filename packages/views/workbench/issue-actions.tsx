"use client";

import { useState } from "react";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { ApiError } from "@multica/core/api";
import { toast } from "sonner";
import { issueKeys } from "@multica/core/issues/queries";
import type { Issue } from "@multica/core/types";
import {
  handoffRequest,
  productScope,
  setDraftPage,
  versionChanged,
  workbenchKeys,
  type WorkbenchCard,
} from "@multica/core/workbench";
import { Button } from "@multica/ui/components/ui/button";
import { Input } from "@multica/ui/components/ui/input";
import { Textarea } from "@multica/ui/components/ui/textarea";
import { useT } from "../i18n";
import { useWorkbenchAccess } from "./access";
import { useBoard } from "./navigation";
import { YunxiaoWriteback } from "./yunxiao-writeback";
import { ProductDiscussion } from "./product-discussion";

export function WorkbenchIssueActions({ issue }: { issue: Issue }) {
  const { t } = useT("layout");
  const access = useWorkbenchAccess();
  const query = useBoard(access);
  const { wsId } = access;
  const client = useQueryClient();
  const [reply, setReply] = useState("");
  const [choice, setChoice] = useState<{ id: string; revision?: number; project: string }>();
  const [draftRevision, setDraftRevision] = useState<number>();
  const refresh = async () => {
    await Promise.all([
      client.invalidateQueries({ queryKey: workbenchKeys(wsId) }),
      client.invalidateQueries({ queryKey: issueKeys.detail(wsId, issue.id) }),
      client.invalidateQueries({ queryKey: issueKeys.list(wsId) }),
    ]);
  };
  const action = useMutation({
    mutationFn: handoffRequest,
    retry: false,
    onSuccess: (result) => {
      if (result === "checkDispatch") toast.warning(t(($) => $.workbench.checkDispatch));
      else toast.success(t(($) => $.workbench[result]));
    },
    onError: (error) => {
      const denied = error instanceof ApiError && (error.status === 401 || error.status === 403);
      toast.error(denied ? t(($) => $.workbench.ownerSessionError) : t(($) => $.workbench.handoffError));
    },
    onSettled: refresh,
  });
  if (!access.data?.enabled || access.isError || wsId !== issue.workspace_id) return null;
  const card = query.data?.cards.find((c) => c.id === issue.id);
  if (!query.data || !card || (!card.source && !card.product_parent)) return null;
  const parent = query.data?.cards.find((c) => c.id === card.product_parent);
  if (card.product_parent && (!parent || parent.version !== card.version || versionChanged(parent) || parent.availability !== "open")) {
    return <p className="my-3 text-label text-warning">{t(($) => $.workbench.reviewSource)}</p>;
  }
  const current = query.data?.projects.find((p) => p.id === issue.project_id);
  const starting = issue.status === "backlog" && !issue.assignee_id;
  const chooseProduct = starting && (card.needs_product || current?.product);
  const options = query.data?.projects.filter((p) => p.product && p.workflow_id && p.lead_type === "agent");
  const selected = choice?.id === issue.id && choice.revision === issue.revision ? choice.project : "";
  const project = (chooseProduct && options?.find((p) => p.id === selected)) || current;
  const lead = query.data?.agents.find((a) => a.id === project?.lead_id);
  if (!chooseProduct && (!lead || !project?.workflow_id || project.lead_type !== "agent")) return null;
  if (card.availability !== "open") {
    return (
      <p className="my-3 text-label text-warning">
        {card.availability === "missing"
          ? t(($) => $.workbench.sourceMissing)
          : t(($) => $.workbench.sourceClosed)}
      </p>
    );
  }
  const deciding = issue.status === "in_review" && !issue.assignee_id && !!card.question;
  const accepting = issue.status === "in_review" && card.mine;
  const handoff = starting || deciding || accepting;
  const stale =
    !issue.revision ||
    issue.revision !== card.revision ||
    card.status !== issue.status ||
    (reply && draftRevision !== issue.revision);
  const disabled = !!stale || versionChanged(card) || action.isPending || query.isError;
  const scope = productScope(card);
  const draft = card.collaboration ? (
    <ProductDiscussion
      wsId={wsId}
      userId={access.userId}
      card={card}
      board={query.data}
      refresh={refresh}
      disabled={!!disabled}
    />
  ) : (
    <>
      {scope && (
        <div className="my-3 space-y-1 text-label wrap-anywhere">
          <p className="font-medium">
            {scope.edition === "school"
              ? t(($) => $.workbench.schoolEdition, { school: scope.school })
              : t(($) => $.workbench.standardEdition)}
          </p>
          <p className="whitespace-pre-wrap text-muted-foreground">{scope.reason}</p>
          {card.product_note && (
            <dl className="space-y-1 pt-2">
              <dt className="font-medium">{t(($) => $.workbench.productSuggestion)}</dt>
              <dd className="whitespace-pre-wrap">{card.product_note.lesson}</dd>
              {card.product_note.pending && (
                <>
                  <dt className="pt-1 font-medium text-warning">{t(($) => $.workbench.toVerify)}</dt>
                  <dd className="whitespace-pre-wrap">{card.product_note.pending}</dd>
                </>
              )}
            </dl>
          )}
          {scope.file && (
            <div className="flex flex-wrap gap-3">
              <DesignLink file={scope.file} node={scope.page} label={t(($) => $.workbench.sourcePage)} />
              <DesignLink file={scope.file} node={scope.frame} label={t(($) => $.workbench.sourceFrame)} />
            </div>
          )}
        </div>
      )}
      {!chooseProduct && (!current?.product || scope?.file) && (
        <DraftPage
          key={card.version + card.product_scope}
          issue={issue}
          card={card}
          disabled={disabled}
          refresh={refresh}
        />
      )}
    </>
  );
  const writeback = card.source && !card.product_parent && !versionChanged(card) && (
    <YunxiaoWriteback issue={issue} user={access.userId} />
  );
  if (!handoff || (card.collaboration && card.collaboration_version !== card.version)) return <>{writeback}{draft}</>;
  const answer = reply.trim();
  const submit = (status: "in_progress" | "done") => {
    if (disabled || !issue.revision || !lead || !project?.workflow_id) return;
    const note = answer
      ? t(($) => $.workbench.ownerReply, { revision: issue.revision }) + "\n\n" + answer
      : undefined;
    action.mutate({
      id: issue.id,
      revision: issue.revision,
      leadId: lead.id,
      projectId: project.id !== issue.project_id ? project.id : undefined,
      status,
      note,
      description: note ? (issue.description ?? "").trimEnd() + "\n\n---\n\n" + note : undefined,
    });
  };
  return (
    <section className="my-4 space-y-3 rounded-card border bg-muted/30 p-3">
      <div className="flex flex-wrap items-center gap-2 text-label font-medium">
        {chooseProduct ? (
          <>
            {card.space_name && <span className="text-muted-foreground">{card.space_name}</span>}
            <select
              aria-label={t(($) => $.workbench.chooseProduct)}
              className="h-8 min-w-0 max-w-full rounded-input border border-input bg-background px-2 text-label focus-visible:outline-ring"
              value={project?.product ? project.id : ""}
              disabled={disabled}
              onChange={(event) => setChoice({ id: issue.id, revision: issue.revision, project: event.target.value })}
            >
              <option value="" disabled>{t(($) => $.workbench.chooseProduct)}</option>
              {options?.map((p) => (
                <option key={p.id} value={p.id}>
                  {p.title}
                </option>
              ))}
            </select>
            {lead?.name}
          </>
        ) : deciding ? card.question : accepting ? t(($) => $.workbench.acceptance) : lead?.name}
        {lead && !lead.online && <span className="text-warning">{t(($) => $.workbench.disconnected)}</span>}
      </div>
      {!starting && (
        <Textarea
          aria-label={t(($) => $.workbench.reply)}
          placeholder={t(($) => $.workbench.reply)}
          value={reply}
          disabled={action.isPending}
          maxLength={4000}
          onChange={(event) => {
            if (!reply) setDraftRevision(issue.revision);
            setReply(event.target.value);
          }}
        />
      )}
      {versionChanged(card) ? (
        <p className="text-label text-warning">{t(($) => $.workbench.reviewSource)}</p>
      ) : stale || query.isError ? (
        <div className="flex flex-wrap items-center gap-2 text-label text-warning">
          {t(($) => $.workbench.changed)}
          <Button size="sm" variant="outline" onClick={refresh}>
            {t(($) => $.workbench.sync)}
          </Button>
          {reply && draftRevision !== issue.revision && (
            <Button size="sm" variant="outline" onClick={() => setDraftRevision(issue.revision)}>
              {t(($) => $.workbench.recheck)}
            </Button>
          )}
        </div>
      ) : (
        <div className="flex flex-wrap items-center gap-2">
          {accepting && (
            <Button size="sm" disabled={disabled || !!answer} onClick={() => submit("done")}>
              {t(($) => $.workbench.accept)}
            </Button>
          )}
          <Button
            size="sm"
            variant={accepting ? "outline" : "default"}
            disabled={disabled || !lead || (!starting && !answer)}
            onClick={() => submit("in_progress")}
          >
            {starting ? t(($) => $.workbench.begin) : t(($) => $.workbench.submitReply, { agent: lead?.name ?? "" })}
          </Button>
        </div>
      )}
      {writeback}
      {draft}
    </section>
  );
}

function DesignLink({ file, node, label }: { file: string; node: string; label: string }) {
  const page = encodeURIComponent(node.replace(":", "-"));
  return (
    <a
      className="text-foreground underline underline-offset-2"
      href={"https://www.figma.com/design/" + encodeURIComponent(file) + "/?node-id=" + page}
      target="_blank"
      rel="noopener noreferrer"
    >
      {label}
    </a>
  );
}

function DraftPage({
  issue,
  card,
  disabled,
  refresh,
}: {
  issue: Issue;
  card: WorkbenchCard;
  disabled: boolean;
  refresh: () => Promise<void>;
}) {
  const { t } = useT("layout");
  const [link, setLink] = useState("");
  const value = issue.metadata?.["workbench.draft"];
  const [version, file, page] = typeof value === "string" ? value.split("/") : [];
  const current = file && page && Number(version) === card.version && !versionChanged(card);
  const update = useMutation({
    mutationFn: setDraftPage,
    retry: false,
    onSuccess: (_, input) => {
      setLink("");
      toast.success(input.link ? t(($) => $.workbench.draftSet) : t(($) => $.workbench.draftCleared));
    },
    onError: () => toast.error(t(($) => $.workbench.draftError)),
    onSettled: refresh,
  });
  const scope = productScope(card);
  const save = (target: string, samePage = false) => {
    if (disabled || update.isPending || !issue.revision) return;
    update.mutate({ id: issue.id, revision: issue.revision, link: target, scope: card.product_scope, same_page: samePage });
  };
  return (
    <details className="my-3 text-label" open={Boolean(scope?.frame && !current)}>
      <summary className="w-fit cursor-pointer font-medium text-muted-foreground hover:text-foreground">
        {current ? t(($) => $.workbench.draftSet) : t(($) => $.workbench.draftPage)}
      </summary>
      <div className="mt-3 space-y-2">
        <p className="text-muted-foreground">
          {card.product_scope ? t(($) => $.workbench.editionHint) : t(($) => $.workbench.draftHint)}
        </p>
        {scope?.file && scope.page && scope.frame && (!current || page !== scope.page) && (
          <Button type="button" variant="outline" size="sm" disabled={disabled || update.isPending}
            onClick={() => save(`https://www.figma.com/design/${scope.file}/?node-id=${scope.page.replace(":", "-")}`, true)}>
            {t(($) => $.workbench.samePageCopy)}
          </Button>
        )}
        {current && (
          <div className="flex flex-wrap items-center gap-2">
            <DesignLink file={file} node={page} label={t(($) => $.workbench.openDraft)} />
            <Button
              size="sm"
              variant="outline"
              disabled={disabled || update.isPending}
              onClick={() => save("")}
            >
              {t(($) => $.workbench.clearDraft)}
            </Button>
          </div>
        )}
        <div className="flex flex-wrap items-center gap-2">
          <Input
            type="url"
            className="min-w-40 flex-1"
            placeholder={t(($) => $.workbench.draftLink)}
            aria-label={t(($) => $.workbench.draftLink)}
            disabled={disabled || update.isPending}
            value={link}
            maxLength={2048}
            onChange={(event) => setLink(event.target.value)}
          />
          <Button
            variant="outline"
            size="sm"
            disabled={disabled || update.isPending || !link.trim()}
            onClick={() => save(link.trim())}
          >
            {t(($) => $.workbench.allowDraft)}
          </Button>
        </div>
      </div>
    </details>
  );
}
