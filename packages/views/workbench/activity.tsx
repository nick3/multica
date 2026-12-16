"use client";

import { useQuery } from "@tanstack/react-query";
import { useWorkspacePaths } from "@multica/core/paths";
import { workbenchHistoryOptions, type WorkbenchActivity, type WorkbenchBoard } from "@multica/core/workbench";
import { AlertCircle, CheckCircle2, MessageSquare } from "@multica/ui/icons";
import { useT } from "../i18n";
import { AppLink } from "../navigation";
import { External, LoadState, linkClass, sourceUrl, useStamp } from "./common";

type Props = { wsId: string; board: WorkbenchBoard };

export function ActivityList({
  entries,
  board,
  compact = false,
}: {
  entries: WorkbenchActivity[];
  board?: WorkbenchBoard;
  compact?: boolean;
}) {
  const stamp = useStamp();
  const paths = useWorkspacePaths();
  const { t } = useT("layout");
  const items = new Map(board?.snapshot.cards.map((item) => [item.code, item]));
  if (!entries.length)
    return <p className="text-label text-muted-foreground">{t(($) => $.workbench.emptyHistory)}</p>;
  return (
    <ol className="space-y-4">
      {entries.map((entry, index) => {
        const item = items.get(entry.code);
        return (
          <li
            key={`${entry.time}-${index}`}
            className="space-y-1 border-l-2 border-surface-border pl-3 text-label"
          >
            <div className="flex flex-wrap items-baseline gap-x-2 gap-y-1">
              {board &&
                (item ? (
                  <AppLink
                    href={paths.workbench("activity", item.key)}
                    className="font-mono text-caption hover:underline"
                  >
                    {entry.code}
                  </AppLink>
                ) : (
                  entry.code && <External href={sourceUrl(entry.code)}>{entry.code}</External>
                ))}
              <time dateTime={entry.time} className="text-caption text-muted-foreground">
                {stamp(entry.time, true)}
              </time>
            </div>
            <p>
              {entry.label} <span className="text-caption text-muted-foreground">{entry.edition}</span>
            </p>
            {!compact && entry.detail && (
              <p className="whitespace-pre-wrap text-muted-foreground wrap-anywhere">{entry.detail}</p>
            )}
            {!compact && entry.thread && (
              <External href={`codex://threads/${entry.thread}`}>
                <MessageSquare className="size-3.5" />
                {t(($) => $.workbench.openThread)}
              </External>
            )}
          </li>
        );
      })}
    </ol>
  );
}

export function ActivityFeed({ wsId, board, limit }: Props & { limit?: number }) {
  const query = useQuery({ ...workbenchHistoryOptions(wsId), refetchInterval: 30_000 });
  if (!query.data) return <LoadState failed={query.isError} retry={query.refetch} />;
  return <ActivityList entries={query.data.events.slice(0, limit)} board={board} compact={!!limit} />;
}

export function ActivityPage({ wsId, board }: Props) {
  const { t } = useT("layout");
  const stamp = useStamp();
  const paths = useWorkspacePaths();
  const query = useQuery({ ...workbenchHistoryOptions(wsId), refetchInterval: 30_000 });
  return (
    <div className="grid gap-8 @4xl:grid-cols-[minmax(0,1fr)_minmax(18rem,0.6fr)]">
      <section className="min-w-0">
        <h2 className="mb-5 text-title font-semibold">{t(($) => $.workbench.events)}</h2>
        <ActivityFeed wsId={wsId} board={board} />
      </section>
      <section className="space-y-4">
        <h2 className="text-title-sm font-semibold">{t(($) => $.workbench.polls)}</h2>
        {board.snapshot.projects.map((project) => {
          const id = board.native?.projects[project.key];
          const count = board.snapshot.cards.filter(
            (item) => item.projectKey === project.key && board.native?.refs[item.key],
          ).length;
          return (
            <div key={project.key} className="space-y-1 rounded-card border p-3">
              {id ? (
                <AppLink href={paths.projectDetail(id)} className={linkClass}>
                  {project.name}
                </AppLink>
              ) : (
                <p>{project.name}</p>
              )}
              <div className="flex flex-wrap items-center gap-1.5 text-label">
                {project.error || project.stale ? (
                  <AlertCircle className="size-4 text-warning" />
                ) : (
                  <CheckCircle2 className="size-4 text-success" />
                )}
                {stamp(project.last)} · {t(($) => $.workbench.mapped, { count })}
              </div>
              {project.error && <p className="text-label text-destructive wrap-anywhere">{project.error}</p>}
            </div>
          );
        })}
        <ol className="divide-y">
          {query.data?.polls.map((row, index) => (
            <li key={`${row.start}-${index}`} className="space-y-1 py-3 text-label">
              <div className="flex flex-wrap items-baseline justify-between gap-1">
                <span>{row.project}</span>
                <time className="text-caption text-muted-foreground">{stamp(row.start)}</time>
              </div>
              {row.error ? (
                <p className="text-destructive wrap-anywhere">{row.error}</p>
              ) : (
                <p className="text-muted-foreground">
                  {t(($) => $.workbench.pollCount, { found: row.count ?? 0, active: row.active ?? 0 })}
                </p>
              )}
            </li>
          ))}
        </ol>
      </section>
    </div>
  );
}
