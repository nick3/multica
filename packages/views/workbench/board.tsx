"use client";

import { useMutation, useQueryClient } from "@tanstack/react-query";
import { ApiError } from "@multica/core/api";
import { toast } from "sonner";
import { issueRouteRef, useWorkspacePaths } from "@multica/core/paths";
import {
  acknowledgeSource,
  lanes,
  productScope,
  workbenchKeys,
  type WorkGroup,
  type WorkbenchLane,
} from "@multica/core/workbench";
import { ArrowRight, CheckCircle2, ChevronRight, CornerDownRight, Layers } from "@multica/ui/icons";
import { Button } from "@multica/ui/components/ui/button";
import { cn } from "@multica/ui/lib/utils";
import { useT } from "../i18n";
import { useStatusLabel } from "../issues/utils/status-label";
import { AppLink } from "../navigation";
import { External, laneStyles, linkClass, sourceUrl, Status, useStamp } from "./common";

interface ListProps {
  wsId: string;
  rows: WorkGroup[];
  offline: boolean;
}

function SourceChange({ row, wsId, offline }: { row: WorkGroup; wsId: string; offline: boolean }) {
  const { t } = useT("layout");
  const client = useQueryClient();
  const stamp = useStamp();
  const { current } = row;
  const code = current.title.match(/^([A-Z0-9]+-\d+)\s*·/)?.[1];
  const action = useMutation({
    mutationFn: acknowledgeSource,
    onSettled: () => client.invalidateQueries({ queryKey: workbenchKeys(wsId) }),
    onError: (error) => {
      const denied = error instanceof ApiError && (error.status === 401 || error.status === 403);
      toast.error(denied ? t(($) => $.workbench.ownerSessionError) : t(($) => $.workbench.changed));
    },
  });
  return (
    <div className="relative flex flex-wrap items-center gap-2 border-t pt-2 text-caption text-muted-foreground">
      <span>
        {stamp(current.version)} → {stamp(current.observed)}
      </span>
      {code && <External href={sourceUrl(code)}>{t(($) => $.workbench.source)}</External>}
      <Button
        variant="outline"
        size="sm"
        disabled={offline || action.isPending}
        onClick={() => action.mutate(current)}
      >
        {t(($) => $.workbench.acknowledge)}
      </Button>
    </div>
  );
}

function Card({
  row,
  wsId,
  offline,
  compact = false,
}: {
  row: WorkGroup;
  wsId: string;
  offline: boolean;
  compact?: boolean;
}) {
  const { t } = useT("layout");
  const paths = useWorkspacePaths();
  const stamp = useStamp();
  const label = useStatusLabel(wsId);
  const { root, current, children, person, reason, project } = row;
  const scope = productScope(root);
  const child = current.id !== root.id;
  const toRoot = current.waiting_draft || (root.collaboration && row.lane === "doing");
  const target = paths.issueDetail(issueRouteRef(toRoot ? root : current));
  const href =
    !toRoot && reason === "question" && current.question_id ? target + "#comment-" + current.question_id : target;
  const question = current.question.replace(/\[.*?\]\(mention:\/\/member\/[\w-]+\)/g, "").trim();
  const progress = children.filter((c) => c.category === "done").length;
  const { tone } = laneStyles[row.lane];
  const showReason = reason !== "doing" && reason !== "done" && reason !== "inbox" && reason !== "blocked";
  return (
    <article
      className={cn(
        "group relative flex flex-col gap-2 rounded-card border bg-background p-3 hover:border-muted-foreground/40 has-[:focus-visible]:ring-2 has-[:focus-visible]:ring-ring",
        !compact && "gap-3 p-4",
      )}
    >
      <div className="flex items-center gap-2 text-caption text-muted-foreground">
        <span className="shrink-0 font-mono tabular-nums">{root.identifier}</span>
        <span className="min-w-0 flex-1 truncate" title={project}>
          {project}
        </span>
        {!compact && <span className="shrink-0 tabular-nums">{stamp(row.updated, true)}</span>}
      </div>
      <div className="flex items-start gap-2">
        <div className="min-w-0 flex-1 space-y-2">
          <h3 className={cn("font-semibold wrap-anywhere", compact ? "text-body" : "text-title-sm")}>
            <AppLink href={href} className="after:absolute after:inset-0 focus-visible:outline-none">
              {root.title}
            </AppLink>
          </h3>
          {(root.space_name || scope) && (
            <div className="flex flex-wrap gap-x-2 text-label text-muted-foreground">
              {root.space_name && <span className="truncate" title={root.space_name}>{root.space_name}</span>}
              {scope && (
                <span className="font-medium text-foreground">
                  {scope.edition === "school"
                    ? t(($) => $.workbench.schoolEdition, { school: scope.school })
                    : t(($) => $.workbench.standardEdition)}
                </span>
              )}
            </div>
          )}
          {root.collaboration && (
            <span className="flex items-center gap-1.5 text-label font-medium text-info">
              <Layers className="size-3.5" />
              {t(($) => $.workbench.collaboration)}
              {root.collaboration === "discussion" && t(($) => $.workbench.discussing)}
            </span>
          )}
          {child && (
            <p className="flex gap-1.5 text-label text-muted-foreground">
              <CornerDownRight className="mt-0.5 size-3.5 shrink-0" />
              {current.title}
            </p>
          )}
          {(reason === "question" || reason === "dispute") && question && (
            <p className="line-clamp-3 text-body wrap-anywhere text-muted-foreground">{question}</p>
          )}
        </div>
        {!compact && (
          <ChevronRight className="mt-1 size-4 shrink-0 text-muted-foreground group-hover:text-foreground" />
        )}
      </div>
      <div className="flex flex-wrap items-center gap-x-2 gap-y-1 text-caption text-muted-foreground">
        <span className={cn("font-medium", tone)}>
          {current.waiting_draft ? t(($) => $.workbench.waitingDraft) : showReason ? t(($) => $.workbench[reason]) : label(current.status)}
        </span>
        {showReason && label(current.status) !== t(($) => $.workbench[reason]) && (
          <span>{label(current.status)}</span>
        )}
        {person && <span>{person}</span>}
        {children.length > 0 && (
          <span className="inline-flex items-center gap-1 tabular-nums">
            <Layers className="size-3.5" />
            {progress}/{children.length}
          </span>
        )}
        {child && !toRoot && (
          <AppLink
            className={cn(linkClass, "relative ml-auto")}
            href={paths.issueDetail(issueRouteRef(root))}
          >
            {t(($) => $.workbench.parent)}
          </AppLink>
        )}
        {compact && <span className="ml-auto tabular-nums">{stamp(row.updated, true)}</span>}
      </div>
      {reason === "changedSource" && <SourceChange row={row} wsId={wsId} offline={offline} />}
    </article>
  );
}

export function Board({ wsId, rows, offline, lane: filter }: ListProps & { lane?: WorkbenchLane }) {
  const { t } = useT("layout");
  return (
    <div className={filter ? "mx-auto max-w-4xl" : "grid h-full w-full grid-cols-5 gap-2 @5xl:gap-3"}>
      {(filter ? [filter] : lanes).map((lane) => {
        const items = rows.filter((row) => row.lane === lane);
        return (
          <section key={lane} className="flex min-h-0 min-w-0 flex-col gap-3">
            <h2 className="flex items-center gap-2 px-1 text-label font-semibold">
              <Status lane={lane} />
              <span className="tabular-nums text-muted-foreground">{items.length}</span>
            </h2>
            <div className="flex min-h-0 flex-1 flex-col gap-2 overflow-y-auto p-1">
              {items.map((row) => (
                <Card key={row.root.id} wsId={wsId} row={row} offline={offline} compact={!filter} />
              ))}
              {!items.length && (
                <p className="rounded-card border border-dashed py-6 text-center text-label text-muted-foreground">
                  {t(($) => $.workbench.emptyLane)}
                </p>
              )}
            </div>
          </section>
        );
      })}
    </div>
  );
}

export function Focus({ wsId, rows, offline, filtered }: ListProps & { filtered: boolean }) {
  const { t } = useT("layout");
  const paths = useWorkspacePaths();
  const waiting = rows.filter((row) => row.lane === "waiting");
  const blocked = rows.filter((row) => row.lane === "blocked");
  return (
    <div className="mx-auto max-w-5xl space-y-6">
      <div className="grid grid-cols-5 gap-2 border-b pb-5">
        {lanes.map((lane) => {
          const { icon: Icon, tone } = laneStyles[lane];
          return (
            <AppLink
              key={lane}
              href={paths.workbench("board") + "&lane=" + lane}
              className="flex min-w-0 flex-col gap-2 rounded-card p-1.5 hover:bg-muted focus-visible:outline-ring @xl:p-3"
            >
              <span className="inline-flex items-center gap-1.5 text-caption text-muted-foreground @lg:text-label">
                <Icon className={cn("hidden size-4 @lg:block", tone)} />
                {t(($) => $.workbench[lane])}
              </span>
              <span className="text-title-lg font-semibold tabular-nums">
                {rows.filter((row) => row.lane === lane).length}
              </span>
            </AppLink>
          );
        })}
      </div>
      {[waiting, blocked].map(
        (items, i) =>
          items.length > 0 && (
            <section key={i} className="space-y-3">
              <h2 className="flex items-center gap-2 text-title-sm font-semibold">
                <Status lane={i === 0 ? "waiting" : "blocked"} />
                <span className="text-label text-muted-foreground">{items.length}</span>
              </h2>
              {items.map((row) => (
                <Card key={row.root.id} wsId={wsId} row={row} offline={offline} />
              ))}
            </section>
          ),
      )}
      {!waiting.length && !blocked.length && (
        <div className="flex flex-col items-center gap-3 py-12">
          <CheckCircle2 className="size-7 text-success" />
          <p className="text-body font-medium">
            {filtered ? t(($) => $.workbench.filtered) : t(($) => $.workbench.nothing)}
          </p>
          <AppLink className={linkClass} href={paths.workbench("board")}>
            {t(($) => $.workbench.openBoard)}
            <ArrowRight className="size-4" />
          </AppLink>
        </div>
      )}
    </div>
  );
}
