"use client";

import { useEffect, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { issueRouteRef, useWorkspacePaths } from "@multica/core/paths";
import {
  workbenchBoardOptions,
  workbenchDetailOptions,
  type WorkbenchBoard,
  type WorkbenchCard,
} from "@multica/core/workbench";
import { ArrowRight } from "@multica/ui/icons";
import { Button } from "@multica/ui/components/ui/button";
import { useT } from "../i18n";
import { AppLink } from "../navigation";
import { ActivityList } from "./activity";
import { StarButton } from "./board";
import { External, LoadState, Status, linkClass, sourceUrl } from "./common";
import { Decision } from "./decision";
import { PrepareDesign, Receipt } from "./delivery";
import { Design, Sources } from "./design";
import type { WorkbenchView } from "./navigation";

type DetailProps = {
  wsId: string;
  board: WorkbenchBoard;
  item: WorkbenchCard;
  visible: WorkbenchCard[];
  view: WorkbenchView;
  offline: boolean;
};

export function ItemDetail({ wsId, board, item, visible, view, offline }: DetailProps) {
  const { t } = useT("layout");
  const paths = useWorkspacePaths();
  const [section, setSection] = useState<"summary" | "source" | "history">(item.pilot ? "summary" : "source");
  const client = useQueryClient();
  const query = useQuery({
    ...workbenchDetailOptions(wsId, item.code, item.rev),
    refetchInterval: (current) => (current.state.data?.publication?.busy ? 1_500 : 10_000),
    refetchOnMount: "always",
  });
  const data = query.data;
  const stale = !!data && (data.card.rev !== item.rev || data.card.key !== item.key);
  useEffect(() => {
    if (stale) void client.invalidateQueries({ queryKey: workbenchBoardOptions(wsId).queryKey });
  }, [client, wsId, stale]);
  if (!data) return <LoadState failed={query.isError} retry={query.refetch} />;
  const { card, publication } = data;
  const disconnected = offline || query.isError;
  const disabled = disconnected || stale;
  const ref = board.native?.refs[card.key];
  const decisions = visible.filter((row) => row.needs);
  const index = decisions.findIndex((row) => row.key === item.key);
  const next = decisions[index + 1] ?? decisions.find((row) => row.key !== item.key);
  const sections = ["summary", "source", "history"] as const;
  return (
    <article className="space-y-5">
      <header className="space-y-3">
        <div className="flex flex-wrap items-center gap-3 text-label text-muted-foreground">
          <span className="font-mono">{card.code}</span>
          <Status label={card.label} lane={card.lane} />
          <span>{card.edition}</span>
          <StarButton wsId={wsId} item={card} offline={disabled} />
          {next && (
            <AppLink className={linkClass + " ml-auto"} href={paths.workbench(view, next.key)}>
              {t(($) => $.workbench.next)}
              <ArrowRight className="size-4" />
            </AppLink>
          )}
        </div>
        <h1 className="text-title-lg font-semibold wrap-anywhere">{card.title}</h1>
        <div className="flex flex-wrap gap-x-4 gap-y-2 text-label text-muted-foreground">
          {ref ? (
            <AppLink href={paths.projectDetail(ref.projectId)} className={linkClass}>
              {card.project}
            </AppLink>
          ) : (
            card.project
          )}
          {ref && (
            <AppLink href={paths.issueDetail(issueRouteRef(ref))} className={linkClass}>
              {t(($) => $.workbench.openItem)} · {ref.identifier}
            </AppLink>
          )}
          <External href={sourceUrl(card.code)}>
            {t(($) => $.workbench.origin)} · {card.cloud}
          </External>
        </div>
      </header>
      {disabled && (
        <p role="status" className="rounded-input bg-warning/10 p-3 text-label">
          {disconnected ? t(($) => $.workbench.outdated) : t(($) => $.workbench.changed)}
        </p>
      )}
      <div className="grid gap-6 @4xl:grid-cols-[minmax(0,1fr)_minmax(18rem,32%)]">
        <div className="min-w-0 space-y-4">
          <div className="flex flex-wrap gap-1 border-b pb-2">
            {sections
              .filter((key) => key !== "summary" || card.pilot || data.plan.summary)
              .map((key) => (
                <Button
                  key={key}
                  size="sm"
                  variant={section === key ? "secondary" : "ghost"}
                  aria-pressed={section === key}
                  onClick={() => setSection(key)}
                >
                  {t(($) => $.workbench[key])}
                </Button>
              ))}
          </div>
          {section === "summary" ? (
            <Design wsId={wsId} data={data} />
          ) : section === "source" ? (
            <Sources wsId={wsId} data={data} />
          ) : (
            <ActivityList entries={data.events} />
          )}
        </div>
        <aside className="min-w-0 space-y-4">
          {!card.pilot && card.active && (
            <p className="text-label text-muted-foreground">{t(($) => $.workbench.dispatchDisabled)}</p>
          )}
          <Decision key={card.rev} wsId={wsId} data={data} disabled={disabled} />
          {publication && (
            <Receipt
              key={publication.signature + publication.id}
              entry={publication}
              wsId={wsId}
              offline={disabled}
            />
          )}
          {data.testPassed && <PrepareDesign item={card} wsId={wsId} offline={disabled} />}
          {card.reviewed && !data.testPassed && (
            <AppLink className={linkClass} href={paths.workbench("delivery")}>
              {t(($) => $.workbench.testGate)}
            </AppLink>
          )}
          {section !== "history" && data.events.length > 0 && (
            <section className="space-y-3 border-t pt-4">
              <h3 className="font-semibold">{t(($) => $.workbench.events)}</h3>
              <ActivityList entries={data.events.slice(0, 3)} compact />
            </section>
          )}
        </aside>
      </div>
    </article>
  );
}
