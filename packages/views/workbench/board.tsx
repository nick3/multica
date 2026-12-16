"use client";

import { useMutation, useQueryClient } from "@tanstack/react-query";
import { toast } from "sonner";
import { issueRouteRef, useWorkspacePaths } from "@multica/core/paths";
import {
  changeWorkbenchCard,
  lanes,
  workbenchKeys,
  type WorkbenchBoard,
  type WorkbenchCard,
} from "@multica/core/workbench";
import { ArrowRight, CheckCircle2, ChevronRight, ImageIcon, Send, Star } from "@multica/ui/icons";
import { Button } from "@multica/ui/components/ui/button";
import { cn } from "@multica/ui/lib/utils";
import { useT } from "../i18n";
import { AppLink } from "../navigation";
import { PreviewImage, Status, linkClass, useActionError, useStamp } from "./common";
import { ActivityFeed } from "./activity";
import type { WorkbenchView } from "./navigation";

export function filterCards(
  cards: WorkbenchCard[],
  filters: { search: string; project: string; starred: boolean },
) {
  const text = filters.search.trim().toLowerCase();
  return cards
    .filter((item) => {
      if (filters.project && item.projectKey !== filters.project) return false;
      if (filters.starred && !item.starred) return false;
      return (
        !text ||
        [
          item.title,
          item.code,
          item.question,
          item.project,
          item.issue,
          item.summary,
          ...item.schools,
          ...item.links,
        ]
          .join(" ")
          .toLowerCase()
          .includes(text)
      );
    })
    .sort(
      (a, b) =>
        Number(b.starred) - Number(a.starred) ||
        Number(b.needs) - Number(a.needs) ||
        Number(!!b.cover) - Number(!!a.cover) ||
        b.updated.localeCompare(a.updated),
    );
}

type BoardProps = { wsId: string; board: WorkbenchBoard; cards: WorkbenchCard[]; offline: boolean };

export function StarButton({ wsId, item, offline }: { wsId: string; item: WorkbenchCard; offline: boolean }) {
  const { t } = useT("layout");
  const client = useQueryClient();
  const message = useActionError();
  const change = useMutation({
    mutationFn: changeWorkbenchCard,
    onError: (error) => toast.error(message(error)),
    onSettled: () => client.invalidateQueries({ queryKey: workbenchKeys(wsId) }),
  });
  const label = item.starred ? t(($) => $.workbench.unstar) : t(($) => $.workbench.star);
  return (
    <Button
      aria-label={label}
      title={label}
      size="icon-xs"
      variant="ghost"
      disabled={offline || change.isPending}
      onClick={() => change.mutate({ code: item.code, rev: item.rev, action: "star", value: !item.starred })}
    >
      <Star className={item.starred ? "fill-current text-warning" : "text-faint-foreground"} />
    </Button>
  );
}

function Tile({
  item,
  board,
  wsId,
  offline,
  view,
}: Omit<BoardProps, "cards"> & { item: WorkbenchCard; view: WorkbenchView }) {
  const paths = useWorkspacePaths();
  const stamp = useStamp();
  const ref = board.native?.refs[item.key];
  const compact = view === "board";
  const main = item.issue || item.question || item.summary;
  return (
    <article
      className={cn(
        "group relative flex min-w-0 flex-col rounded-card border bg-surface transition-colors hover:border-ring/50 focus-within:border-ring",
        compact ? "gap-2.5 p-2 @5xl:p-3" : "gap-3 p-4 @lg:p-5",
      )}
    >
      <div className="flex flex-wrap items-center gap-x-2 gap-y-1 text-caption text-muted-foreground">
        <span className="font-mono">{item.code}</span>
        <span
          className={cn("min-w-0 flex-1 truncate", compact && "@3xl:@max-5xl:order-last @3xl:@max-5xl:basis-full")}
          title={item.project}
        >
          {item.project}
        </span>
        {!compact && <Status lane={item.lane} label={item.label} />}
        <div className="relative z-10 ml-auto">
          <StarButton item={item} wsId={wsId} offline={offline} />
        </div>
      </div>
      <div className={cn("flex min-w-0 gap-4", compact ? "flex-col" : "items-start")}>
        <div className="min-w-0 flex-1 space-y-2">
          <h3 className={cn("font-semibold wrap-anywhere", compact ? "text-body" : "text-title-sm")}>
            <AppLink
              className="after:absolute after:inset-0 focus-visible:outline-none"
              href={paths.workbench(view, item.key)}
            >
              {item.title}
            </AppLink>
          </h3>
          {main && (
            <p
              className={cn(
                "wrap-anywhere",
                compact ? "line-clamp-3 text-label text-muted-foreground" : "text-body-lg",
                item.issue && "text-destructive",
              )}
            >
              {main}
            </p>
          )}
          {!compact && item.summary && main !== item.summary && (
            <p className="line-clamp-2 text-label text-muted-foreground">{item.summary}</p>
          )}
        </div>
        {item.cover && (
          <PreviewImage
            key={item.cover}
            wsId={wsId}
            path={item.cover}
            label={item.title}
            className={cn(
              "aspect-video rounded-input border bg-muted object-cover object-top",
              compact ? "w-full" : "hidden w-1/3 max-w-60 @lg:block",
            )}
          />
        )}
      </div>
      <div className="flex flex-wrap items-center gap-x-2 gap-y-1 text-caption text-muted-foreground">
        {compact ? <span className="truncate">{item.label}</span> : <span>{item.edition}</span>}
        {ref && (
          <AppLink
            href={paths.issueDetail(issueRouteRef(ref))}
            className="relative z-10 font-mono hover:underline"
          >
            {ref.identifier}
          </AppLink>
        )}
        <time dateTime={item.updated} className="ml-auto">
          {stamp(item.updated, true)}
        </time>
        {!compact && <ChevronRight className="size-4 group-hover:text-foreground" />}
      </div>
    </article>
  );
}

export function Board({ cards, ...props }: BoardProps) {
  const { t } = useT("layout");
  const stopped = cards.filter((item) => item.lane === "stopped");
  return (
    <>
      <div className="grid grid-cols-5 items-start gap-2 @5xl:gap-3">
        {lanes.map((lane) => {
          const items = cards.filter((item) => item.lane === lane);
          return (
            <section key={lane} className="min-w-0 space-y-2.5" aria-label={t(($) => $.workbench[lane])}>
              <h2 className="sticky top-0 z-20 flex items-center gap-2 bg-background py-2 pl-1 text-body font-medium">
                <Status lane={lane} />
                <span className="text-label text-muted-foreground tabular-nums">{items.length}</span>
              </h2>
              {items.length === 0 && (
                <p className="rounded-card border border-dashed py-7 text-center text-label text-faint-foreground">
                  {t(($) => $.workbench.emptyLane)}
                </p>
              )}
              {items.map((item) => (
                <Tile key={item.key} item={item} view="board" {...props} />
              ))}
            </section>
          );
        })}
      </div>
      {stopped.length > 0 && (
        <details className="mt-6 border-t py-3">
          <summary className="cursor-pointer text-label text-muted-foreground">
            {t(($) => $.workbench.stopped)} · {stopped.length}
          </summary>
          <div className="mt-3 grid grid-cols-5 gap-3">
            {stopped.map((item) => (
              <Tile key={item.key} item={item} view="board" {...props} />
            ))}
          </div>
        </details>
      )}
    </>
  );
}

export function ReviewList({
  view,
  cards,
  filtered,
  ...props
}: BoardProps & { view: "focus" | "review"; filtered: boolean }) {
  const { t } = useT("layout");
  const paths = useWorkspacePaths();
  const focus = view === "focus";
  const selected = cards.filter((item) => (focus ? item.needs : item.pilot || item.hasDesign));
  const standalone = focus && !filtered ? props.board.snapshot.standalone : 0;
  const count = selected.length + standalone;
  return (
    <div className={cn("grid gap-7", focus && "@4xl:grid-cols-[minmax(0,1fr)_17rem]")}>
      <section className="min-w-0">
        <div className="mb-4 flex items-center gap-2">
          <h2 className="text-title font-semibold">
            {focus ? t(($) => $.workbench.list) : t(($) => $.workbench.review)}
          </h2>
          <span className="text-label text-muted-foreground">{count}</span>
          <AppLink className={cn(linkClass, "ml-auto")} href={paths.workbench("board")}>
            {t(($) => $.workbench.openBoard)}
            <ArrowRight className="size-3.5" />
          </AppLink>
        </div>
        {standalone > 0 && (
          <AppLink
            className="mb-3 flex items-center gap-2 rounded-card border p-4 font-medium hover:bg-muted"
            href={paths.workbench("delivery")}
          >
            <Send className="size-4" />
            {t(($) => $.workbench.receipts)} · {standalone}
            <ChevronRight className="ml-auto size-4" />
          </AppLink>
        )}
        {!count && (
          <div className="flex min-h-52 flex-col items-center justify-center gap-3 text-muted-foreground">
            {focus ? <CheckCircle2 className="size-7 text-success" /> : <ImageIcon className="size-7" />}
            {filtered
              ? t(($) => $.workbench.filtered)
              : focus
                ? t(($) => $.workbench.nothing)
                : t(($) => $.workbench.emptyReview)}
          </div>
        )}
        <div className={cn("grid gap-3", !focus && "@5xl:grid-cols-2")}>
          {selected.map((item) => (
            <Tile key={item.key} item={item} view={view} {...props} />
          ))}
        </div>
      </section>
      {focus && (
        <aside className="min-w-0 space-y-6 @4xl:border-l @4xl:pl-5">
          <section>
            <h2 className="mb-3 text-body font-semibold">{t(($) => $.workbench.workOverview)}</h2>
            <div className="flex flex-wrap gap-x-5 gap-y-3 @4xl:flex-col">
              {lanes.map((lane) => (
                <div key={lane} className="flex items-center justify-between gap-3 text-label">
                  <Status lane={lane} />
                  <span className="font-medium tabular-nums">
                    {cards.filter((item) => item.lane === lane).length}
                  </span>
                </div>
              ))}
            </div>
          </section>
          <section className="border-t pt-4">
            <AppLink
              href={paths.workbench("activity")}
              className="mb-3 flex items-center gap-1 font-semibold hover:underline"
            >
              {t(($) => $.workbench.events)}
              <ChevronRight className="size-4" />
            </AppLink>
            <ActivityFeed wsId={props.wsId} board={props.board} limit={5} />
          </section>
        </aside>
      )}
    </div>
  );
}
