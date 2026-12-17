"use client";

import { useMutation, useQueryClient } from "@tanstack/react-query";
import { toast } from "sonner";
import { useWorkspacePaths } from "@multica/core/paths";
import { setDispatch, workbenchKeys, type WorkbenchBoard } from "@multica/core/workbench";
import { Switch } from "@multica/ui/components/ui/switch";
import {
  ArrowUpRight,
  BookOpen,
  Bot,
  CalendarClock,
  ChevronRight,
  Layers,
  Pause,
  Play,
} from "@multica/ui/icons";
import { cn } from "@multica/ui/lib/utils";
import { useT } from "../i18n";
import { OwnerPassword } from "./owner-password";
import { YunxiaoConnection } from "./yunxiao-connection";
import { AppLink } from "../navigation";
import { linkClass, useStamp } from "./common";

export function IntakeStatus({ board }: { board: WorkbenchBoard }) {
  const { t } = useT("layout");
  const paths = useWorkspacePaths();
  const stamp = useStamp();
  const pilot = board.automations.find((row) => row.intake);
  if (!pilot) return null;
  const agent = board.agents.find((row) => row.id === pilot.assignee_id);
  const paused = pilot.status !== "active";
  const failed = pilot.last_status === "failed";
  const Icon = paused ? Pause : Play;
  return (
    <AppLink className={cn(linkClass, "min-w-0 truncate")} href={paths.autopilotDetail(pilot.id)}>
      <Icon
        className={cn(
          "size-3.5 shrink-0",
          paused || !agent?.online || failed ? "text-warning" : "text-success",
        )}
      />
      <span className="truncate">
        {paused
          ? t(($) => $.workbench.paused)
          : !agent?.online
            ? t(($) => $.workbench.disconnected)
            : failed
              ? t(($) => $.workbench.runFailed)
              : pilot.next_run_at
                ? t(($) => $.workbench.nextRun, { time: stamp(pilot.next_run_at, true) })
                : t(($) => $.workbench.noSchedule)}
      </span>
      <ChevronRight className="size-3.5 shrink-0" />
    </AppLink>
  );
}

const rowClass =
  "flex min-w-0 items-center gap-3 border-b px-2 py-3 text-body hover:bg-muted/60 focus-visible:outline-ring";
export function Team({ board, wsId, offline }: { board: WorkbenchBoard; wsId: string; offline: boolean }) {
  const { t } = useT("layout");
  const client = useQueryClient();
  const intake = board.automations.find((pilot) => pilot.intake);
  const dispatch = useMutation({
    mutationFn: setDispatch,
    retry: false,
    onError: () => toast.error(t(($) => $.workbench.dispatchError)),
    onSettled: () => client.invalidateQueries({ queryKey: workbenchKeys(wsId) }),
  });
  const paths = useWorkspacePaths();
  const stamp = useStamp();
  const agents = new Map(board.agents.map((a) => [a.id, a]));
  return (
    <div className="mx-auto max-w-5xl space-y-8 pb-12 md:pb-0">
      <section>
        <div className="mb-2 flex items-center justify-between gap-3">
          <AppLink
            className="flex items-center gap-2 text-title-sm font-semibold hover:underline"
            href={paths.autopilots()}
          >
            <CalendarClock className="size-4" />
            {t(($) => $.workbench.automations)}
          </AppLink>
          <AppLink className={linkClass} href={paths.settings() + "?tab=mcp"}>
            {t(($) => $.workbench.connections)}
            <ArrowUpRight className="size-3.5" />
          </AppLink>
        </div>
        {board.automations.map((pilot) => (
          <AppLink key={pilot.id} href={paths.autopilotDetail(pilot.id)} className={rowClass}>
            <div className="min-w-0 flex-1 space-y-1">
              <h3 className="font-medium">{pilot.title}</h3>
              <div className="flex flex-wrap gap-x-3 text-label text-muted-foreground">
                <span>{agents.get(pilot.assignee_id)?.name}</span>
                <span>
                  {pilot.last_run_at
                    ? t(($) => $.workbench.lastRun, { time: stamp(pilot.last_run_at) })
                    : t(($) => $.workbench.noRuns)}
                </span>
                {pilot.status === "active" && (
                  <span>
                    {pilot.next_run_at
                      ? t(($) => $.workbench.nextRun, { time: stamp(pilot.next_run_at) })
                      : t(($) => $.workbench.noSchedule)}
                  </span>
                )}
                {pilot.last_status === "failed" && (
                  <span className="text-destructive">{t(($) => $.workbench.runFailed)}</span>
                )}
              </div>
            </div>
            <span className={cn("text-label", pilot.status === "active" ? "text-success" : "text-warning")}>
              {pilot.status === "active" ? t(($) => $.workbench.enabled) : t(($) => $.workbench.paused)}
            </span>
            <ChevronRight className="size-4 text-muted-foreground" />
          </AppLink>
        ))}
        {intake && (
          <div className="flex items-center gap-3 px-2 py-3">
            <div className="mr-auto space-y-1">
              <div className="font-medium">{t(($) => $.workbench.autoDispatch)}</div>
              <p className="text-label text-muted-foreground">{t(($) => $.workbench.dispatchHint)}</p>
            </div>
            <Switch
              checked={board.auto_dispatch}
              aria-label={t(($) => $.workbench.autoDispatch)}
              disabled={offline || dispatch.isPending}
              onCheckedChange={(enabled) => dispatch.mutate({ pilot: intake.id, enabled })}
            />
          </div>
        )}
        {intake && <YunxiaoConnection key={wsId} wsId={wsId} offline={offline} />}
      </section>
      <OwnerPassword key={wsId} wsId={wsId} offline={offline} />
      <section>
        <div className="mb-3 flex items-center justify-between gap-3">
          <AppLink
            className="flex items-center gap-2 text-title-sm font-semibold hover:underline"
            href={paths.agents()}
          >
            <Bot className="size-4" />
            {t(($) => $.workbench.agents)}
          </AppLink>
          <AppLink className={linkClass} href={paths.runtimes()}>
            {t(($) => $.workbench.runtimes)}
            <ArrowUpRight className="size-3.5" />
          </AppLink>
        </div>
        <div className="grid gap-3 @xl:grid-cols-2">
          {board.agents.map((agent) => (
            <AppLink
              key={agent.id}
              href={paths.agentDetail(agent.id)}
              className="space-y-3 rounded-card border p-4 hover:bg-muted/50 focus-visible:outline-ring"
            >
              <div className="flex flex-wrap items-center gap-2">
                <h3 className="mr-auto font-semibold">{agent.name}</h3>
                <span
                  className={cn("size-2 rounded-full", agent.online ? "bg-success" : "bg-muted-foreground")}
                />
                <span className="text-label text-muted-foreground">
                  {agent.online ? t(($) => $.workbench.online) : t(($) => $.workbench.disconnected)}
                </span>
              </div>
              <div className="flex flex-wrap items-center gap-x-4 gap-y-1 text-label text-muted-foreground tabular-nums">
                <span>
                  {t(($) => $.workbench.running)} {agent.running}/{agent.max_concurrent_tasks}
                </span>
                <span>
                  {t(($) => $.workbench.queued)} {agent.queued}
                </span>
                <span>MCP {agent.connections}</span>
              </div>
            </AppLink>
          ))}
        </div>
      </section>
      {board.projects.filter((project) => project.product).length > 1 && (
        <section className="space-y-2">
          <AppLink
            className="inline-flex items-center gap-2 text-title-sm font-semibold hover:underline"
            href={paths.workbench("board") + "&project=collaboration"}
          >
            <Layers className="size-4" />
            {t(($) => $.workbench.collaboration)}
            <ChevronRight className="size-4 text-muted-foreground" />
          </AppLink>
          <p className="text-label text-muted-foreground">{t(($) => $.workbench.collaborationHint)}</p>
        </section>
      )}
      <div className="grid gap-7 @2xl:grid-cols-2">
        <section>
          <AppLink
            className="flex items-center gap-2 text-title-sm font-semibold hover:underline"
            href={paths.projects()}
          >
            <Layers className="size-4" />
            {t(($) => $.workbench.projects)}
          </AppLink>
          {board.projects.map((project) => (
            <AppLink key={project.id} href={paths.projectDetail(project.id)} className={rowClass}>
              <span className="min-w-0 flex-1 font-medium">{project.title}</span>
              <span className="truncate text-label text-muted-foreground">
                {project.lead_type === "agent" && agents.get(project.lead_id)?.name}
              </span>
              <ChevronRight className="size-4 shrink-0 text-muted-foreground" />
            </AppLink>
          ))}
        </section>
        <section>
          <AppLink
            className="flex items-center gap-2 text-title-sm font-semibold hover:underline"
            href={paths.docs()}
          >
            <BookOpen className="size-4" />
            {t(($) => $.workbench.knowledge)}
          </AppLink>
          {board.folders.map((folder) => (
            <div key={folder.id} className="flex items-center gap-3 border-b">
              <AppLink
                href={paths.docFolder(folder.id)}
                className={cn(rowClass, "flex-1 border-b-0")}
              >
                <span className="min-w-0 flex-1 font-medium">{folder.title}</span>
                <ChevronRight className="size-4 shrink-0 text-muted-foreground" />
              </AppLink>
              {folder.home_id && (
                <AppLink
                  className={cn(linkClass, "max-w-1/2 py-2 pr-2")}
                  href={paths.docDetail(folder.home_id)}
                  aria-label={t(($) => $.workbench.managerHomeFor, { product: folder.title })}
                >
                  {t(($) => $.workbench.managerHome)}
                  <ArrowUpRight className="size-3.5 shrink-0" />
                </AppLink>
              )}
            </div>
          ))}
        </section>
      </div>
    </div>
  );
}
