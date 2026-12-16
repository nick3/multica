"use client";

import { useState } from "react";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { toast } from "sonner";
import {
  changeWorkbenchCard,
  useReviewDrafts,
  workbenchKeys,
  type WorkbenchDetail,
} from "@multica/core/workbench";
import { ArrowRight, Flag, MessageSquare, RotateCcw } from "@multica/ui/icons";
import { Button } from "@multica/ui/components/ui/button";
import { Textarea } from "@multica/ui/components/ui/textarea";
import { cn } from "@multica/ui/lib/utils";
import { useT } from "../i18n";
import { useActionError } from "./common";

export function Decision({ wsId, data, disabled }: { wsId: string; data: WorkbenchDetail; disabled: boolean }) {
  const { t } = useT("layout");
  const client = useQueryClient();
  const { card, plan } = data;
  const message = useActionError();
  const [mode, setMode] = useState<"note" | "flag" | null>(null);
  const [note, setNote] = useState("");
  const key = `${wsId}:${card.key}:${card.rev}`;
  const text = useReviewDrafts((state) => state.draft[key] ?? "");
  const choice = useReviewDrafts((state) => state.draft[`${key}:choice`] ?? "");
  const setDraft = useReviewDrafts((state) => state.setDraft);
  const choices =
    plan.choices.length === 2 && plan.choices[0]?.startsWith("A") && plan.choices[1]?.startsWith("B");
  const feedback = choices && choice !== "custom" ? choice : text.trim();
  const change = useMutation({
    mutationFn: changeWorkbenchCard,
    retry: false,
    onError: (error) => toast.error(message(error)),
    onSuccess: (_, params) => {
      if (params.action === "reply") setDraft({ [key]: "", [`${key}:choice`]: "" });
      setNote("");
      setMode(null);
      toast.success(params.action === "reply" ? t(($) => $.workbench.queued) : t(($) => $.workbench.updated));
    },
    onSettled: () => client.invalidateQueries({ queryKey: workbenchKeys(wsId) }),
  });
  const busy = disabled || change.isPending;
  const base = { code: card.code, rev: card.rev };
  return (
    <div className="space-y-4">
      {card.canReply && (
        <fieldset disabled={busy} className="min-w-0 space-y-3 rounded-card border bg-surface p-4">
          <h2 className="text-title-sm font-semibold">{card.question || t(($) => $.workbench.feedback)}</h2>
          {choices && (
            <div className="space-y-2" role="radiogroup" aria-label={card.question}>
              {[...plan.choices, t(($) => $.workbench.custom)].map((label, index) => {
                const value = index === 2 ? "custom" : label[0];
                return (
                  <label
                    key={value}
                    className={cn(
                      "flex cursor-pointer items-start gap-2 rounded-input border p-3 text-body leading-relaxed hover:bg-muted",
                      choice === value && "border-brand bg-brand/5",
                    )}
                  >
                    <input
                      className="mt-1 shrink-0 accent-brand"
                      name="decision"
                      type="radio"
                      value={value}
                      checked={choice === value}
                      onChange={() => setDraft({ [`${key}:choice`]: value })}
                    />
                    <span>{label}</span>
                  </label>
                );
              })}
            </div>
          )}
          {(!choices || choice === "custom") && (
            <Textarea
              aria-label={t(($) => $.workbench.feedback)}
              placeholder={t(($) => $.workbench.feedback)}
              rows={4}
              maxLength={1500}
              value={text}
              onChange={(event) => setDraft({ [key]: event.target.value })}
            />
          )}
          {plan.recommendation && (
            <p className="text-label leading-relaxed text-muted-foreground">{plan.recommendation}</p>
          )}
          {(choice || text) && <p className="text-caption text-muted-foreground">{t(($) => $.workbench.draft)}</p>}
          <div className="flex flex-wrap justify-end gap-2">
            {card.canAccept && (
              <Button
                disabled={busy}
                variant="outline"
                onClick={() => change.mutate({ ...base, action: "accept" })}
              >
                {t(($) => $.workbench.accept)}
              </Button>
            )}
            <Button
              disabled={!feedback || busy}
              onClick={() => change.mutate({ ...base, action: "reply", text: feedback })}
            >
              {change.isPending ? t(($) => $.workbench.pending) : t(($) => $.workbench.decide)}
              <ArrowRight />
            </Button>
          </div>
        </fieldset>
      )}
      {card.issue && (
        <div className="space-y-2 rounded-card border border-destructive/30 p-3 text-label">
          <p>{card.issue}</p>
          {card.canRetry && (
            <Button size="sm" disabled={busy} onClick={() => change.mutate({ ...base, action: "retry" })}>
              {t(($) => $.workbench.retryAgent)}
            </Button>
          )}
        </div>
      )}
      {card.canReopen && (
        <Button
          size="sm"
          variant="outline"
          disabled={busy}
          onClick={() => change.mutate({ ...base, action: "reopen" })}
        >
          <RotateCcw />
          {t(($) => $.workbench.reopen)}
        </Button>
      )}
      {mode ? (
        <div className="space-y-2">
          <Textarea
            rows={3}
            maxLength={1500}
            value={note}
            onChange={(event) => setNote(event.target.value)}
            aria-label={mode === "flag" ? t(($) => $.workbench.flagReason) : t(($) => $.workbench.note)}
            placeholder={mode === "flag" ? t(($) => $.workbench.flagReason) : t(($) => $.workbench.note)}
          />
          <div className="flex justify-end gap-2">
            <Button
              size="sm"
              variant="ghost"
              onClick={() => {
                setMode(null);
                setNote("");
              }}
            >
              {t(($) => $.workbench.cancel)}
            </Button>
            <Button
              disabled={!note.trim() || busy}
              size="sm"
              onClick={() => change.mutate({ ...base, action: mode, text: note.trim() })}
            >
              {t(($) => $.workbench.save)}
            </Button>
          </div>
        </div>
      ) : (
        <div className="flex flex-wrap gap-1">
          <Button variant="ghost" size="sm" disabled={busy} onClick={() => setMode("note")}>
            <MessageSquare />
            {t(($) => $.workbench.note)}
          </Button>
          {card.flag ? (
            <Button
              variant="ghost"
              size="sm"
              disabled={busy}
              onClick={() => change.mutate({ ...base, action: "resolve" })}
            >
              <Flag />
              {t(($) => $.workbench.resolve)}
            </Button>
          ) : (
            card.active &&
            card.lane !== "done" && (
              <Button variant="ghost" size="sm" disabled={busy} onClick={() => setMode("flag")}>
                <Flag />
                {t(($) => $.workbench.flag)}
              </Button>
            )
          )}
        </div>
      )}
    </div>
  );
}
