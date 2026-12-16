"use client";

import { useState } from "react";
import { useQueryClient } from "@tanstack/react-query";
import { useWorkspacePaths } from "@multica/core/paths";
import { workbenchKeys, type WorkbenchBoard } from "@multica/core/workbench";
import { AlertCircle, ArrowLeft, RefreshCw, Star } from "@multica/ui/icons";
import { Button } from "@multica/ui/components/ui/button";
import { Input } from "@multica/ui/components/ui/input";
import { cn } from "@multica/ui/lib/utils";
import { useT } from "../i18n";
import { PageHeader, PAGE_GUTTER, PAGE_RAIL } from "../layout/page-header";
import { AppLink, useNavigation } from "../navigation";
import { useWorkbenchAccess } from "./access";
import { ActivityPage } from "./activity";
import { Board, ReviewList, filterCards } from "./board";
import { LoadState, linkClass, useStamp } from "./common";
import { DeliveryPage } from "./delivery";
import { ItemDetail } from "./detail";
import { useBoard, useWorkbenchView, viewIcons, views, type WorkbenchView } from "./navigation";

export function WorkbenchPage() {
  const { t } = useT("layout");
  const paths = useWorkspacePaths();
  const { searchParams } = useNavigation();
  const view = useWorkbenchView();
  const Icon = viewIcons[view];
  const access = useWorkbenchAccess();
  const stamp = useStamp();
  const client = useQueryClient();
  const enabled = access.available && access.data?.enabled === true;
  const query = useBoard(access.wsId, enabled);
  const board = enabled ? query.data : undefined;
  const last = board?.snapshot.projects
    .map((project) => project.last)
    .filter(Boolean)
    .sort()[0];
  const selected = searchParams.get("item");
  const refresh = () => {
    if (!enabled) return void access.refetch();
    void client.invalidateQueries({ queryKey: workbenchKeys(access.wsId) });
  };
  return (
    <div className="@container flex min-h-0 min-w-0 flex-1 flex-col bg-background text-body text-foreground">
      <PageHeader>
        {selected ? (
          <AppLink className={linkClass} href={paths.workbench(view)}>
            <ArrowLeft className="size-4" />
            {t(($) => $.workbench[view])}
          </AppLink>
        ) : (
          <>
            <Icon className="size-4 text-muted-foreground" />
            <h1 className="font-medium">{t(($) => $.workbench[view])}</h1>
          </>
        )}
        <div className="flex flex-1 items-center justify-end gap-2 text-caption text-muted-foreground">
          {last && (
            <span className="hidden @md:inline">
              {board?.snapshot.syncing
                ? t(($) => $.workbench.syncing)
                : t(($) => $.workbench.lastSync, { time: stamp(last, true) })}
            </span>
          )}
          <Button
            size="icon-sm"
            variant="ghost"
            aria-label={t(($) => $.workbench.sync)}
            onClick={refresh}
            disabled={query.isFetching}
          >
            <RefreshCw className={cn("size-4", query.isFetching && "animate-spin motion-reduce:animate-none")} />
          </Button>
        </div>
      </PageHeader>
      {enabled && !selected && (
        <nav
          className={cn(
            PAGE_GUTTER,
            "flex shrink-0 gap-4 overflow-x-auto border-b py-2 text-label whitespace-nowrap md:hidden",
          )}
        >
          {views.map((key) => (
            <AppLink
              key={key}
              className={cn(view === key ? "font-semibold" : "text-muted-foreground")}
              href={paths.workbench(key)}
            >
              {t(($) => $.workbench[key])}
            </AppLink>
          ))}
        </nav>
      )}
      {!enabled && !access.isLoading && !access.isError ? (
        <p className="p-6 text-muted-foreground">{t(($) => $.workbench.unavailable)}</p>
      ) : !board ? (
        <LoadState failed={query.isError || access.isError} retry={refresh} />
      ) : (
        <Content
          key={`${access.wsId}:${view}`}
          wsId={access.wsId}
          board={board}
          view={view}
          selected={selected}
          offline={query.isError}
        />
      )}
    </div>
  );
}

function Content({
  wsId,
  board,
  view,
  selected,
  offline,
}: {
  wsId: string;
  board: WorkbenchBoard;
  view: WorkbenchView;
  selected: string | null;
  offline: boolean;
}) {
  const { t } = useT("layout");
  const paths = useWorkspacePaths();
  const [search, setSearch] = useState("");
  const [project, setProject] = useState("");
  const [starred, setStarred] = useState(false);
  const { cards, projects } = board.snapshot;
  const item = selected && cards.find((row) => row.key === selected);
  const delayed = projects.some((row) => row.stale || row.error);
  const missing = !board.native || cards.some((row) => !board.native?.refs[row.key]);
  const visible = filterCards(cards, { project, search, starred });
  const filtered = !!(project || search || starred);
  const clear = () => {
    setProject("");
    setSearch("");
    setStarred(false);
  };
  const showFilters = !selected && (view === "board" || view === "review" || view === "focus");
  const wide = !selected && view === "board";
  return (
    <>
      {(offline || delayed || missing) && (
        <div
          role="status"
          className={cn(PAGE_GUTTER, "flex items-center gap-2 border-b bg-warning/10 py-2 text-label")}
        >
          <AlertCircle className="size-4 shrink-0 text-warning" />
          {offline ? (
            <span>
              {t(($) => $.workbench.offline)} {t(($) => $.workbench.outdated)}
            </span>
          ) : (
            <AppLink href={paths.workbench("activity")} className="hover:underline">
              {delayed
                ? t(($) => $.workbench.late)
                : board.native
                  ? t(($) => $.workbench.unmapped)
                  : t(($) => $.workbench.mapDelayed)}
            </AppLink>
          )}
        </div>
      )}
      {showFilters && (
        <div className={cn(PAGE_GUTTER, "flex shrink-0 flex-wrap items-center gap-2 border-b py-2")}>
          <select
            aria-label={t(($) => $.workbench.allProjects)}
            value={project}
            onChange={(event) => setProject(event.target.value)}
            className="h-8 max-w-40 min-w-0 rounded-input border border-input bg-background px-2 text-label focus-visible:outline-ring @xl:max-w-80"
          >
            <option value="">{t(($) => $.workbench.allProjects)}</option>
            {projects.map((row) => (
              <option key={row.key} value={row.key}>
                {row.name}
              </option>
            ))}
          </select>
          <Button
            variant={starred ? "brandSubtle" : "ghost"}
            size="sm"
            aria-pressed={starred}
            onClick={() => setStarred(!starred)}
            aria-label={t(($) => $.workbench.followed)}
          >
            <Star className={cn("size-4", starred && "fill-current")} />
            <span className="hidden @lg:inline">{t(($) => $.workbench.followed)}</span>
          </Button>
          <Input
            type="search"
            aria-label={t(($) => $.workbench.search)}
            placeholder={t(($) => $.workbench.search)}
            value={search}
            onChange={(event) => setSearch(event.target.value)}
            className="ml-auto min-w-32 flex-1 @lg:max-w-64"
          />
          {filtered && (
            <Button size="sm" variant="ghost" onClick={clear}>
              {t(($) => $.workbench.reset)}
            </Button>
          )}
        </div>
      )}
      <div key={selected || view} className={cn("min-h-0 flex-1 overflow-auto", wide && "bg-muted/30")}>
        <div className={cn(PAGE_GUTTER, "py-5", wide ? "min-w-[960px] @3xl:min-w-[744px]" : PAGE_RAIL)}>
          {selected ? (
            item ? (
              <ItemDetail wsId={wsId} board={board} item={item} visible={visible} view={view} offline={offline} />
            ) : (
              <p>{t(($) => $.workbench.noItem)}</p>
            )
          ) : view === "activity" ? (
            <ActivityPage wsId={wsId} board={board} />
          ) : view === "delivery" ? (
            <DeliveryPage wsId={wsId} board={board} offline={offline} />
          ) : view === "board" ? (
            <Board wsId={wsId} board={board} cards={visible} offline={offline} />
          ) : (
            <ReviewList
              wsId={wsId}
              board={board}
              cards={visible}
              view={view}
              filtered={filtered}
              offline={offline}
            />
          )}
        </div>
      </div>
    </>
  );
}
