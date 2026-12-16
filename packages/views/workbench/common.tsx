"use client";

import type { ReactNode } from "react";
import type { WorkbenchLane } from "@multica/core/workbench";
import { AlertCircle, ArrowUpRight, CheckCircle2, CircleDot, Clock, Inbox } from "@multica/ui/icons";
import { Button } from "@multica/ui/components/ui/button";
import { cn } from "@multica/ui/lib/utils";
import { useLocale, useT } from "../i18n";

export const laneStyles = {
  inbox: { icon: Inbox, tone: "text-muted-foreground" },
  doing: { icon: Clock, tone: "text-info" },
  blocked: { icon: AlertCircle, tone: "text-destructive" },
  waiting: { icon: CircleDot, tone: "text-warning" },
  done: { icon: CheckCircle2, tone: "text-success" },
};

export function Status({ lane, label }: { lane: WorkbenchLane; label?: string }) {
  const { t } = useT("layout");
  const { icon: Icon, tone } = laneStyles[lane];
  return (
    <span className="inline-flex shrink-0 items-center gap-1.5">
      <Icon className={cn("size-4", tone)} />
      {label || t(($) => $.workbench[lane])}
    </span>
  );
}

export function useStamp() {
  const locale = useLocale();
  return (value: string | number, brief = false) => {
    const date = new Date(value);
    if (!value || Number.isNaN(date.valueOf())) return "—";
    return date.toLocaleString(locale, {
      ...(brief && date.toDateString() === new Date().toDateString()
        ? {}
        : { month: "short", day: "numeric" }),
      hour: "2-digit",
      minute: "2-digit",
      hour12: false,
    });
  };
}

export function LoadState({ failed, retry }: { failed: boolean; retry: () => void }) {
  const { t } = useT("layout");
  return (
    <div
      role="status"
      className="flex min-h-36 flex-1 flex-col items-center justify-center gap-3 text-body text-muted-foreground"
    >
      {failed ? t(($) => $.workbench.offline) : t(($) => $.workbench.loading)}
      {failed && (
        <Button size="sm" variant="outline" onClick={retry}>
          {t(($) => $.workbench.retry)}
        </Button>
      )}
    </div>
  );
}

export const linkClass =
  "inline-flex items-center gap-1 text-label font-medium text-muted-foreground hover:text-foreground hover:underline focus-visible:outline-ring";

export function sourceUrl(code: string) {
  return `https://devops.aliyun.com/projex/task/${encodeURIComponent(code)}`;
}

export function External({ href, children }: { href: string; children: ReactNode }) {
  return (
    <a className={linkClass} href={href} target="_blank" rel="noopener noreferrer">
      {children}
      <ArrowUpRight className="size-3.5 shrink-0" />
    </a>
  );
}
