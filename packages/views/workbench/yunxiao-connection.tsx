"use client";

import { useRef, useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { toast } from "sonner";
import { useAuthStore } from "@multica/core/auth";
import {
  configureYunxiao,
  yunxiaoOptions,
  type YunxiaoAction,
  type YunxiaoUser,
} from "@multica/core/workbench";
import { Button } from "@multica/ui/components/ui/button";
import { Input } from "@multica/ui/components/ui/input";
import { useT } from "../i18n";

export function YunxiaoConnection({ wsId, offline }: { wsId: string; offline: boolean }) {
  const { t } = useT("layout");
  const userId = useAuthStore((state) => state.user?.id) ?? "";
  const client = useQueryClient();
  const options = yunxiaoOptions(wsId, userId);
  const { data } = useQuery({ ...options, enabled: !!userId && !offline, retry: false });
  // Never put a PAT in the query cache, mutation variables or a persisted draft.
  const input = useRef<HTMLInputElement>(null);
  const [verified, setVerified] = useState<YunxiaoUser | null>(null);
  const change = useMutation({
    retry: false,
    networkMode: "always",
    mutationFn: (action: YunxiaoAction) =>
      action === "codex" || action === "paused"
        ? configureYunxiao(action)
        : configureYunxiao(action, input.current?.value, verified?.id),
    onSuccess: (account) => {
      setVerified(account);
      if (account) return;
      if (input.current) input.current.value = "";
      toast.success(t(($) => $.workbench.yxSaved));
      return client.invalidateQueries({ queryKey: options.queryKey });
    },
    onError: () => {
      setVerified(null);
      toast.error(t(($) => $.workbench.yxFailed));
    },
  });
  if (!data) return null;
  const disabled = change.isPending || offline || !data.available;
  return (
    <div className="space-y-2 border-t px-2 py-3">
      <h3 className="font-medium">{t(($) => $.workbench.yxTitle)}</h3>
      <p className="break-all text-label text-muted-foreground" aria-live="polite">
        {data.organization} · {data.mode === "token"
          ? [data.user?.name, data.user?.id].filter(Boolean).join(" · ")
          : data.mode === "codex" ? "Codex Apps"
          : data.mode === "paused" ? t(($) => $.workbench.paused)
          : t(($) => $.workbench.yxFailed)}
      </p>
      <p className="text-label text-muted-foreground">
        {data.available ? t(($) => $.workbench.yxHint) : t(($) => $.workbench.yxKey)}
      </p>
      <form
        className="flex flex-wrap items-center gap-2"
        onSubmit={(event) => {
          event.preventDefault();
          if (!disabled) change.mutate(verified ? "token" : "probe");
        }}
      >
        <Input
          ref={input}
          required
          type="password"
          autoComplete="new-password"
          className="w-full max-w-sm"
          aria-label={t(($) => $.workbench.yxToken)}
          placeholder={t(($) => $.workbench.yxToken)}
          disabled={disabled}
          onChange={() => setVerified(null)}
        />
        <Button type="submit" disabled={disabled} size="sm">
          {verified ? t(($) => $.workbench.yxUse) : t(($) => $.workbench.yxTest)}
        </Button>
        {data.mode === "token" && (
          <Button type="button" variant="outline" size="sm" disabled={disabled} onClick={() => change.mutate("paused")}>
            {t(($) => $.workbench.yxRemove)}
          </Button>
        )}
        {data.mode === "paused" && (
          <Button type="button" variant="outline" size="sm" disabled={disabled} onClick={() => change.mutate("codex")}>
            {t(($) => $.workbench.yxRestore)}
          </Button>
        )}
      </form>
      {verified && <p className="break-all text-label" role="status">{t(($) => $.workbench.yxPending)}<br /><span>{verified.name} · {verified.id}</span></p>}
    </div>
  );
}
