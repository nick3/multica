"use client";

import { useState } from "react";
import { useMutation, useQuery } from "@tanstack/react-query";
import { toast } from "sonner";
import { issueRouteRef, useWorkspacePaths } from "@multica/core/paths";
import {
  collaborationOptions,
  decideCollaboration,
  restartCollaboration,
  productScope,
  type Collaboration,
  type WorkbenchBoard,
  type WorkbenchCard,
} from "@multica/core/workbench";
import { Button } from "@multica/ui/components/ui/button";
import { Collapsible, CollapsibleContent, CollapsibleTrigger } from "@multica/ui/components/ui/collapsible";
import { Textarea } from "@multica/ui/components/ui/textarea";
import { ChevronRight, Layers } from "@multica/ui/icons";
import { cn } from "@multica/ui/lib/utils";
import { useT } from "../i18n";
import { useStatusLabel } from "../issues/utils/status-label";
import { AppLink } from "../navigation";
import { linkClass, LoadState, useStamp } from "./common";

interface DiscussionProps {
  wsId: string;
  userId: string;
  board: WorkbenchBoard;
  card: WorkbenchCard;
  refresh: () => Promise<void>;
  disabled: boolean;
}

function messageText(content: string) {
  return content.replace(/^\[@PM\]\(mention:\/\/agent\/[\w-]+\)\s*/, "");
}

function Decision({ data, disabled, refresh }: Pick<DiscussionProps, "disabled" | "refresh"> & { data: Collaboration }) {
  const { t } = useT("layout");
  const [message, setMessage] = useState("");
  const [revision, setRevision] = useState(data.revision);
  const submit = useMutation({
    mutationFn: decideCollaboration,
    retry: false,
    onSuccess: (resumed) => {
      if (resumed) toast.success(t(($) => $.workbench.handedOff));
      else toast.warning(t(($) => $.workbench.checkDispatch));
    },
    onError: () => toast.error(t(($) => $.workbench.handoffError)),
    onSettled: refresh,
  });
  const stale = message && revision !== data.revision;
  return (
    <div className="space-y-2 rounded-card border bg-background p-3">
      <h4 className="font-medium text-warning">{t(($) => $.workbench.dispute)}</h4>
      <p className="whitespace-pre-wrap">{data.discussion.dispute}</p>
      <Textarea
        aria-label={t(($) => $.workbench.reply)}
        placeholder={t(($) => $.workbench.reply)}
        maxLength={4000}
        value={message}
        disabled={submit.isPending}
        onChange={(event) => {
          if (!message) setRevision(data.revision);
          setMessage(event.target.value);
        }}
      />
      {stale ? (
        <div className="flex flex-wrap items-center gap-2 text-label text-warning">
          {t(($) => $.workbench.changed)}
          <Button size="sm" variant="outline" onClick={() => setRevision(data.revision)}>
            {t(($) => $.workbench.recheck)}
          </Button>
        </div>
      ) : (
        <Button
          size="sm"
          disabled={disabled || submit.isPending || submit.isSuccess || !message.trim()}
          onClick={() => submit.mutate({ id: data.id, revision, version: data.version, message: message.trim() })}
        >
          {t(($) => $.workbench.resumePlan)}
        </Button>
      )}
    </div>
  );
}

export function ProductDiscussion({ wsId, userId, card, board, refresh, disabled }: DiscussionProps) {
  const { t } = useT("layout");
  const paths = useWorkspacePaths();
  const stamp = useStamp();
  const label = useStatusLabel(wsId);
  const query = useQuery({
    ...collaborationOptions(wsId, userId, card.id),
    refetchInterval: card.status === "done" ? false : 15_000,
  });
  const restart = useMutation({
    mutationFn: restartCollaboration,
    retry: false,
    onSuccess: (resumed) => {
      if (resumed) toast.success(t(($) => $.workbench.handedOff));
      else toast.warning(t(($) => $.workbench.checkDispatch));
    },
    onError: () => toast.error(t(($) => $.workbench.handoffError)),
    onSettled: refresh,
  });
  const data = query.data;
  if (!data || query.isError) return <LoadState failed={query.isError} retry={refresh} />;
  const { discussion, messages, tasks } = data;
  const lead = board.projects.find((project) => project.id === discussion.lead);
  const person = (id: string) => board.agents.find((agent) => agent.id === id)?.name;
  const comment = (id: string) => messages.find((m) => m.id === id);
  const link = (id: string) => paths.issueDetail(issueRouteRef(card)) + "#comment-" + id;
  const decision = comment(discussion.decision);
  const report = tasks.every((task) => task.status === "done") && comment(discussion.report);
  const members = [discussion.lead, ...Object.keys(discussion.members).filter((id) => id !== discussion.lead)];
  const pending = discussion.phase === "decision" && !data.paused && card.status === "in_progress" && !!discussion.dispute;
  const turn = discussion.members[discussion.turn];
  const showPositions = discussion.phase === "discussion" || discussion.phase === "decision";
  const outdated = data.version > discussion.version;
  return (
    <section className="my-4 min-w-0 space-y-3 rounded-card border bg-muted/30 p-4 text-body wrap-anywhere">
      <div className="flex flex-wrap items-center gap-2">
        <Layers className="size-4 text-muted-foreground" />
        <h3 className="mr-auto font-semibold">{t(($) => $.workbench.collaboration)}</h3>
        {lead && <span className="text-label text-muted-foreground">{t(($) => $.workbench.lead, { project: lead.title })}</span>}
      </div>
      {outdated ? (
        <div className="space-y-2 text-label">
          <p className="text-warning">{t(($) => $.workbench.restartHint)}</p>
          <Button
            size="sm"
            variant="outline"
            onClick={() => restart.mutate(card)}
            disabled={data.revision !== card.revision || restart.isPending || restart.isSuccess || disabled}
          >
            {t(($) => $.workbench.restart)}
          </Button>
        </div>
      ) : data.paused && <p className="text-label text-warning">{t(($) => $.workbench.reviewSource)}</p>}
      {report && (
        <div className="space-y-1">
          <AppLink className={linkClass} href={link(report.id)}>{t(($) => $.workbench.combinedResult)}</AppLink>
          <p className="whitespace-pre-wrap">{messageText(report.content)}</p>
        </div>
      )}
      {discussion.consensus && (
        <dl className="grid gap-2">
          {(["consensus", "dependencies", "acceptance"] as const).map((field) => (
            <div key={field} className="grid gap-x-3 gap-y-1 sm:grid-cols-[7rem_1fr]">
              <dt className="text-label font-medium text-muted-foreground">
                {field === "acceptance" ? t(($) => $.workbench.criteria) : t(($) => $.workbench[field])}
              </dt>
              <dd className="whitespace-pre-wrap">{discussion[field]}</dd>
            </div>
          ))}
        </dl>
      )}
      {decision && (
        <div className="space-y-1 border-l-2 border-success pl-3">
          <p className="text-label text-muted-foreground">{discussion.dispute}</p>
          <AppLink className={linkClass} href={link(decision.id)}>{t(($) => $.workbench.myDecision)}</AppLink>
          <p className="whitespace-pre-wrap">{messageText(decision.content)}</p>
        </div>
      )}
      <ul className="divide-y border-y">
        {members.map((id) => {
          const member = discussion.members[id];
          const task = tasks.find((item) => item.project_id === id);
          const branch = board.cards.find((item) => item.id === task?.id);
          const scope = branch && productScope(branch);
          const result = task?.status === "done" && comment(task.delivery);
          return (
            <li key={id} className="space-y-1 py-2.5">
              <div className="flex flex-wrap items-center gap-x-3 gap-y-1 text-label">
                <span className="mr-auto font-medium">{person(member?.agent_id ?? "")}</span>
                {scope && <span className="text-muted-foreground">{scope.edition === "school"
                  ? t(($) => $.workbench.schoolEdition, { school: scope.school })
                  : t(($) => $.workbench.standardEdition)}</span>}
                {task && <span className={cn(result ? "text-success" : "text-info")}>{label(task.status)}</span>}
                {showPositions && member?.position === "agree" && (
                  <span className="text-success">{t(($) => $.workbench.positionAgreed)}</span>
                )}
                {showPositions && member?.position === "question" && (
                  <span className="text-info">{t(($) => $.workbench.positionQuestion)}</span>
                )}
                {showPositions && member?.position === "disagree" && (
                  <span className="text-warning">{t(($) => $.workbench.positionDisputed)}</span>
                )}
                {turn && discussion.turn === id && <span className="text-info">{t(($) => $.workbench.discussing)}</span>}
              </div>
              {task ? (
                <AppLink className="block font-medium hover:underline" href={paths.issueDetail(issueRouteRef(task))}>
                  <span className="mr-2 font-mono text-caption text-muted-foreground">{task.identifier}</span>
                  {task.title}
                </AppLink>
              ) : member?.work && <p>{member.work}</p>}
              {result && (
                <AppLink className="block text-label whitespace-pre-wrap text-muted-foreground hover:underline" href={link(result.id)}>
                  {result.content}
                </AppLink>
              )}
            </li>
          );
        })}
      </ul>
      {pending && (
        <Decision
          key={discussion.thread}
          data={data}
          disabled={disabled || data.revision !== card.revision || data.version !== card.version}
          refresh={refresh}
        />
      )}
      <Collapsible defaultOpen={discussion.phase === "discussion"}>
        <div className="flex flex-wrap items-center justify-between gap-2">
          <CollapsibleTrigger className="group inline-flex items-center gap-1.5 text-label font-medium">
            <ChevronRight className="size-4 transition-transform duration-200 ease-ui-out group-aria-expanded:rotate-90 motion-reduce:transition-none" />
            {t(($) => $.workbench.discussionLog)}
          </CollapsibleTrigger>
          <AppLink href={link(discussion.thread)} className={linkClass}>{t(($) => $.workbench.openThread)}</AppLink>
        </div>
        <CollapsibleContent>
          <ol className="space-y-3 pt-3">
            {messages.map((m) => (
              <li key={m.id} className="space-y-1 border-l-2 pl-3">
                <AppLink href={link(m.id)} className={linkClass}>
                  {m.author_type === "member" ? t(($) => $.workbench.myDecision) : person(m.author_id)}
                  <time className="ml-1 text-caption tabular-nums">{stamp(m.created_at, true)}</time>
                </AppLink>
                <p className="whitespace-pre-wrap">{messageText(m.content)}</p>
              </li>
            ))}
          </ol>
        </CollapsibleContent>
      </Collapsible>
    </section>
  );
}
