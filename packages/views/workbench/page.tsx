"use client";

import { useEffect, useMemo, useState } from "react";
import { useQueryClient } from "@tanstack/react-query";
import { issueRouteRef, useWorkspacePaths } from "@multica/core/paths";
import { filterWork, groupWork, lanes, workbenchKeys, type WorkbenchBoard } from "@multica/core/workbench";
import { AlertCircle, RefreshCw } from "@multica/ui/icons";
import { Button } from "@multica/ui/components/ui/button";
import { Input } from "@multica/ui/components/ui/input";
import { cn } from "@multica/ui/lib/utils";
import { useT } from "../i18n";
import { PageHeader, PAGE_GUTTER, PAGE_RAIL } from "../layout/page-header";
import { AppLink, useNavigation } from "../navigation";
import { useWorkbenchAccess } from "./access";
import { Board, Focus } from "./board";
import { LoadState } from "./common";
import { useBoard, useWorkbenchView, viewIcons, views, type WorkbenchView } from "./navigation";
import { IntakeStatus, Team } from "./team";

export function WorkbenchPage() {
  const { t } = useT("layout");
  const paths = useWorkspacePaths();
  const view = useWorkbenchView();
  const Icon = viewIcons[view];
  const access = useWorkbenchAccess();
  const client = useQueryClient();
  const enabled = access.available && access.data?.enabled === true;
  const query = useBoard(access);
  const board = enabled && !access.isError ? query.data : undefined;
  const { searchParams, replace } = useNavigation();
  const item = searchParams.get("item");
  const selected = item && board?.cards.find((card) => card.source_hash === item);
  useEffect(() => {
    if (selected) replace(paths.issueDetail(issueRouteRef(selected)));
  }, [selected, paths, replace]);
  const refresh = () => {
    if (!enabled) return void access.refetch();
    void client.invalidateQueries({ queryKey: workbenchKeys(access.wsId) });
  };
  return (
    <div className="@container flex min-h-0 min-w-0 flex-1 flex-col bg-background text-body text-foreground">
      <PageHeader>
        <Icon className="size-4 shrink-0 text-muted-foreground" />
        <h1 className="shrink-0 font-medium">{t(($) => $.workbench[view])}</h1>
        <div className="ml-auto flex min-w-0 items-center justify-end gap-2 text-caption text-muted-foreground">
          {board && view !== "team" && <IntakeStatus board={board} />}
          <Button
            size="icon-sm"
            variant="ghost"
            aria-label={t(($) => $.workbench.sync)}
            onClick={refresh}
            disabled={query.isFetching}
          >
            <RefreshCw
              className={cn("size-4", query.isFetching && "animate-spin motion-reduce:animate-none")}
            />
          </Button>
        </div>
      </PageHeader>
      {enabled && (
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
          key={access.wsId + view}
          board={board}
          view={view}
          wsId={access.wsId}
          offline={query.isError}
        />
      )}
    </div>
  );
}

const selectClass =
  "h-8 min-w-0 max-w-36 rounded-input border border-input bg-background px-2 text-label focus-visible:outline-ring @xl:max-w-64";
function Content({
  wsId,
  view,
  board,
  offline,
}: {
  wsId: string;
  view: WorkbenchView;
  board: WorkbenchBoard;
  offline: boolean;
}) {
  const { t } = useT("layout");
  const paths = useWorkspacePaths();
  const { replace, searchParams } = useNavigation();
  const [search, setSearch] = useState("");
  const requested = searchParams.get("project");
  const project = requested === "collaboration" ? requested : board.projects.find((p) => p.id === requested)?.id ?? "";
  const lane = view === "board" ? lanes.find((v) => v === searchParams.get("lane")) : undefined;
  const groups = useMemo(() => groupWork(board), [board]);
  const visible = filterWork(groups, project, search);
  const filtered = !!(project || search || lane);
  const changeFilters = (nextProject: string, nextLane = "") => {
    const query = new URLSearchParams();
    if (nextProject) query.set("project", nextProject);
    if (nextLane) query.set("lane", nextLane);
    const base = paths.workbench(view);
    replace(query.size ? base + (base.includes("?") ? "&" : "?") + query : base);
  };
  const clear = () => {
    setSearch("");
    if (project || lane) changeFilters("");
  };
  const wide = view === "board" && !lane;
  return (
    <>
      {offline && (
        <div
          role="status"
          className={cn(PAGE_GUTTER, "flex items-center gap-2 border-b bg-warning/10 py-2 text-label")}
        >
          <AlertCircle className="size-4 shrink-0 text-warning" />
          {t(($) => $.workbench.offline)} {t(($) => $.workbench.outdated)}
        </div>
      )}
      {view !== "team" && (
        <div className={cn(PAGE_GUTTER, "flex shrink-0 flex-wrap items-center gap-2 border-b py-2")}>
          <select
            className={selectClass}
            aria-label={t(($) => $.workbench.allProjects)}
            value={project}
            onChange={(event) => changeFilters(event.target.value, lane)}
          >
            <option value="">{t(($) => $.workbench.allProjects)}</option>
            <option value="collaboration">{t(($) => $.workbench.collaboration)}</option>
            {board.projects.map((row) => (
              <option key={row.id} value={row.id}>
                {row.title}
              </option>
            ))}
          </select>
          {view === "board" && (
            <select
              className={selectClass}
              aria-label={t(($) => $.workbench.allStates)}
              value={lane ?? ""}
              onChange={(event) => changeFilters(project, event.target.value)}
            >
              <option value="">
                {t(($) => $.workbench.allStates)} · {visible.length}
              </option>
              {lanes.map((key) => (
                <option key={key} value={key}>
                  {t(($) => $.workbench[key])} · {visible.filter((r) => r.lane === key).length}
                </option>
              ))}
            </select>
          )}
          <Input
            type="search"
            aria-label={t(($) => $.workbench.search)}
            placeholder={t(($) => $.workbench.search)}
            value={search}
            onChange={(event) => setSearch(event.target.value)}
            className="ml-auto min-w-36 flex-1 @lg:max-w-64"
          />
          {filtered && (
            <Button size="sm" variant="ghost" onClick={clear}>
              {t(($) => $.workbench.reset)}
            </Button>
          )}
        </div>
      )}
      <div className={cn("min-h-0 flex-1 overflow-auto", wide && "bg-muted/30")}>
        <div className={cn(PAGE_GUTTER, "py-5", wide ? "h-full min-w-[915px]" : PAGE_RAIL)}>
          {view === "team" ? (
            <Team board={board} wsId={wsId} offline={offline} />
          ) : view === "board" ? (
            <Board rows={visible} wsId={wsId} offline={offline} lane={lane} />
          ) : (
            <Focus rows={visible} wsId={wsId} offline={offline} filtered={filtered} />
          )}
        </div>
      </div>
    </>
  );
}
