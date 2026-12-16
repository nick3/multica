"use client";

import { useState } from "react";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { toast } from "sonner";
import { issueKeys } from "@multica/core/issues/queries";
import type { Issue } from "@multica/core/types";
import {
  handoffRequest,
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

export function WorkbenchIssueActions({ issue }: { issue: Issue }) {
  const { t } = useT("layout");
  const access = useWorkbenchAccess();
  const query = useBoard(access);
  const { wsId } = access;
  const client = useQueryClient();
  const [reply, setReply] = useState("");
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
    onError: () => toast.error(t(($) => $.workbench.handoffError)),
    onSettled: refresh,
  });
  if (!access.data?.enabled || access.isError || wsId !== issue.workspace_id) return null;
  const card = query.data?.cards.find((c) => c.id === issue.id);
  const project = query.data?.projects.find((p) => p.id === issue.project_id);
  const lead = query.data?.agents.find((a) => a.id === project?.lead_id);
  if (!card?.source || !lead || !project?.workflow_id || project.lead_type !== "agent") return null;
  if (card.availability !== "open") {
    return (
      <p className="my-3 text-label text-warning">
        {card.availability === "missing"
          ? t(($) => $.workbench.sourceMissing)
          : t(($) => $.workbench.sourceClosed)}
      </p>
    );
  }
  const starting = issue.status === "backlog" && !issue.assignee_id;
  const deciding = issue.status === "in_review" && !issue.assignee_id && !!card.question;
  const accepting = issue.status === "in_review" && card.mine;
  const handoff = starting || deciding || accepting;
  const stale =
    !issue.revision ||
    issue.revision !== card.revision ||
    card.status !== issue.status ||
    (reply && draftRevision !== issue.revision);
  const disabled = !!stale || versionChanged(card) || action.isPending || query.isError;
  const draft = (
    <DraftPage key={card.version} issue={issue} card={card} disabled={disabled} refresh={refresh} />
  );
  if (!handoff) return draft;
  const answer = reply.trim();
  const submit = (status: "in_progress" | "done") => {
    if (disabled || !issue.revision) return;
    const note = answer
      ? t(($) => $.workbench.ownerReply, { revision: issue.revision }) + "\n\n" + answer
      : undefined;
    action.mutate({
      id: issue.id,
      revision: issue.revision,
      leadId: lead.id,
      status,
      note,
      description: note ? (issue.description ?? "").trimEnd() + "\n\n---\n\n" + note : undefined,
    });
  };
  return (
    <section className="my-4 space-y-3 rounded-card border bg-muted/30 p-3">
      <div className="flex flex-wrap items-center gap-2 text-label font-medium">
        {deciding ? card.question : accepting ? t(($) => $.workbench.acceptance) : lead.name}
        {!lead.online && <span className="text-warning">{t(($) => $.workbench.disconnected)}</span>}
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
            disabled={disabled || (!starting && !answer)}
            onClick={() => submit("in_progress")}
          >
            {starting ? t(($) => $.workbench.begin) : t(($) => $.workbench.submitReply, { agent: lead.name })}
          </Button>
        </div>
      )}
      {draft}
    </section>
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
  const save = (target: string) => {
    if (disabled || update.isPending || !issue.revision) return;
    update.mutate({ id: issue.id, revision: issue.revision, link: target });
  };
  return (
    <details className="my-3 text-label">
      <summary className="w-fit cursor-pointer font-medium text-muted-foreground hover:text-foreground">
        {current ? t(($) => $.workbench.draftSet) : t(($) => $.workbench.draftPage)}
      </summary>
      <div className="mt-3 space-y-2">
        <p className="text-muted-foreground">{t(($) => $.workbench.draftHint)}</p>
        {current && (
          <div className="flex flex-wrap items-center gap-2">
            <a
              className="text-foreground underline underline-offset-2"
              href={`https://www.figma.com/design/${encodeURIComponent(file)}/?node-id=${encodeURIComponent(page.replace(":", "-"))}`}
              target="_blank"
              rel="noopener noreferrer"
            >
              {t(($) => $.workbench.openDraft)}
            </a>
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
