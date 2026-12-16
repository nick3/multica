"use client";

import { useEffect, useRef, useState, type ReactNode } from "react";
import { useQuery } from "@tanstack/react-query";
import { ApiError } from "@multica/core/api";
import { workbenchScreenOptions, type WorkbenchLane } from "@multica/core/workbench";
import {
  AlertCircle,
  ArrowUpRight,
  CheckCircle2,
  CircleDashed,
  CircleDot,
  Clock,
  ImageIcon,
  Inbox,
} from "@multica/ui/icons";
import { Button } from "@multica/ui/components/ui/button";
import { cn } from "@multica/ui/lib/utils";
import { useLocale, useT } from "../i18n";

export const laneStyles = {
  inbox: { icon: Inbox, tone: "text-muted-foreground" },
  doing: { icon: Clock, tone: "text-info" },
  blocked: { icon: AlertCircle, tone: "text-destructive" },
  waiting: { icon: CircleDot, tone: "text-warning" },
  done: { icon: CheckCircle2, tone: "text-success" },
  stopped: { icon: CircleDashed, tone: "text-muted-foreground" },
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
  return (value: string, brief = false) => {
    const date = new Date(value);
    if (!value || Number.isNaN(date.valueOf())) return "—";
    return date.toLocaleString(locale, {
      ...(brief && date.toDateString() === new Date().toDateString() ? {} : { month: "short", day: "numeric" }),
      hour: "2-digit",
      minute: "2-digit",
      hour12: false,
    });
  };
}

export function useActionError() {
  const { t } = useT("layout");
  return (error: unknown) => {
    if (error instanceof ApiError && [400, 409].includes(error.status)) return error.message;
    return t(($) => $.workbench.failed);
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

export function PreviewImage({
  wsId,
  path,
  label,
  className,
}: {
  wsId: string;
  path: string;
  label: string;
  className?: string;
}) {
  const { t } = useT("layout");
  const placeholder = useRef<HTMLSpanElement>(null);
  const [visible, setVisible] = useState(false);
  const { data, isError } = useQuery({ ...workbenchScreenOptions(wsId, path), enabled: visible });
  const [url, setUrl] = useState("");
  useEffect(() => {
    const target = placeholder.current;
    if (!target) return;
    if (typeof IntersectionObserver === "undefined") {
      setVisible(true);
      return;
    }
    const observer = new IntersectionObserver(
      (entries) => {
        if (!entries.some((entry) => entry.isIntersecting)) return;
        setVisible(true);
        observer.disconnect();
      },
      { rootMargin: "200px" },
    );
    observer.observe(target);
    return () => observer.disconnect();
  }, []);
  useEffect(() => {
    if (!data) return;
    const src = URL.createObjectURL(data);
    setUrl(src);
    return () => URL.revokeObjectURL(src);
  }, [data]);
  if (!url)
    return (
      <span
        ref={placeholder}
        className={cn(
          "flex items-center justify-center gap-2 bg-muted text-caption text-muted-foreground",
          className,
        )}
      >
        <ImageIcon className="size-4" />
        {isError && t(($) => $.workbench.noImage)}
      </span>
    );
  return <img src={url} className={className} alt={label} />;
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
