"use client";

import { useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { toast } from "sonner";
import { useWorkspacePaths } from "@multica/core/paths";
import {
  changeWorkbenchDelivery,
  workbenchDeliveryOptions,
  workbenchKeys,
  type WorkbenchBoard,
  type WorkbenchCard,
  type WorkbenchDelivery,
} from "@multica/core/workbench";
import { AlertCircle, CheckCircle2, ChevronRight, Send } from "@multica/ui/icons";
import { Button } from "@multica/ui/components/ui/button";
import { Checkbox } from "@multica/ui/components/ui/checkbox";
import { Input } from "@multica/ui/components/ui/input";
import { useT } from "../i18n";
import { AppLink } from "../navigation";
import { External, LoadState, sourceUrl, useActionError, useStamp } from "./common";

function useDelivery(wsId: string) {
  const { t } = useT("layout");
  const client = useQueryClient();
  const message = useActionError();
  return useMutation({
    mutationFn: changeWorkbenchDelivery,
    retry: false,
    onError: (error) => toast.error(message(error)),
    onSuccess: (_, action) =>
      toast.success(
        action.action === "prepare" ? t(($) => $.workbench.deliveryReady) : t(($) => $.workbench.deliveryUpdated),
      ),
    onSettled: () => client.invalidateQueries({ queryKey: workbenchKeys(wsId) }),
  });
}

type Props = { wsId: string; offline: boolean };

export function PrepareDesign({ wsId, item, offline }: Props & { item: WorkbenchCard }) {
  const { t } = useT("layout");
  const prepare = useDelivery(wsId);
  if (!item.reviewed) return null;
  return (
    <Button
      size="sm"
      variant="outline"
      disabled={prepare.isPending || offline}
      onClick={() => prepare.mutate({ action: "prepare", code: item.code, edition: item.edition, kind: "design" })}
    >
      {prepare.isPending ? t(($) => $.workbench.pending) : t(($) => $.workbench.previewAction)}
    </Button>
  );
}

function TestPreview({ wsId, offline, sample }: Props & { sample: string }) {
  const { t } = useT("layout");
  const [code, setCode] = useState("");
  const prepare = useDelivery(wsId);
  return (
    <section className="space-y-3 rounded-card border p-4">
      <h3 className="font-semibold">{t(($) => $.workbench.test)}</h3>
      <p>{t(($) => $.workbench.testGate)}</p>
      <blockquote className="border-l-2 pl-3 text-label text-muted-foreground">{sample}</blockquote>
      <form
        className="flex flex-wrap items-center gap-2"
        onSubmit={(event) => {
          event.preventDefault();
          if (!offline && !prepare.isPending)
            prepare.mutate({ action: "prepare", code: code.trim(), kind: "test" });
        }}
      >
        <Input
          className="min-w-36 flex-1"
          aria-label={t(($) => $.workbench.testCode)}
          placeholder={t(($) => $.workbench.testCode)}
          maxLength={50}
          value={code}
          onChange={(event) => setCode(event.target.value.toUpperCase())}
        />
        <Button
          size="sm"
          variant="outline"
          type="submit"
          disabled={offline || prepare.isPending || !/^[A-Z0-9]+-\d+$/.test(code.trim())}
        >
          {prepare.isPending ? t(($) => $.workbench.pending) : t(($) => $.workbench.previewAction)}
        </Button>
      </form>
      <p className="text-caption text-muted-foreground">{t(($) => $.workbench.testHint)}</p>
    </section>
  );
}

export function Receipt({ wsId, entry, offline }: Props & { entry: WorkbenchDelivery }) {
  const { t } = useT("layout");
  const stamp = useStamp();
  const [checked, setChecked] = useState(false);
  const result = useDelivery(wsId);
  const disabled = offline || result.isPending;
  const decide = (action: "approve" | "check" | "withdraw") => {
    setChecked(false);
    result.mutate({ action, id: entry.id, signature: entry.signature });
  };
  const times = [
    [t(($) => $.workbench.created), entry.created],
    [t(($) => $.workbench.approved), entry.approved],
    [t(($) => $.workbench.sent), entry.started],
    [t(($) => $.workbench.status), entry.updated],
  ];
  return (
    <article className="space-y-3 rounded-card border bg-surface p-4 wrap-anywhere">
      <div className="flex flex-wrap items-center justify-between gap-2 text-label">
        <span>
          {entry.project} · {entry.edition}
        </span>
        <strong>{entry.status}</strong>
      </div>
      <h3 className="font-semibold">
        <External href={sourceUrl(entry.code)}>
          {entry.code} · {entry.title}
        </External>
      </h3>
      <div className="flex flex-wrap gap-x-4 gap-y-1 text-label">
        <span>
          {t(($) => $.workbench.actor)} {entry.actor}
        </span>
        <span>
          {t(($) => $.workbench.externalState)} {entry.cloud}
        </span>
      </div>
      {entry.canApprove && <p className="text-label">{t(($) => $.workbench.approvalHint)}</p>}
      <div className="rounded-input bg-muted/60 p-3 leading-relaxed whitespace-pre-wrap select-text">
        {entry.body}
      </div>
      {entry.links.map((link) => (
        <div key={link.url}>
          <External href={link.url}>{link.name}</External>
        </div>
      ))}
      <div className="flex flex-wrap gap-x-4 gap-y-2 text-caption text-muted-foreground">
        {times.map(
          ([label, value]) =>
            value && (
              <span key={label}>
                {label} {stamp(value)}
              </span>
            ),
        )}
      </div>
      <details className="text-caption text-muted-foreground">
        <summary className="cursor-pointer">{t(($) => $.workbench.signature)}</summary>
        <code>{entry.signature}</code>
      </details>
      {entry.problem && <p className="text-label text-destructive">{entry.problem}</p>}
      {entry.verified && entry.comment_id && (
        <p className="flex items-center gap-2 text-label">
          <CheckCircle2 className="size-4 text-success" />
          {t(($) => $.workbench.verified)} · {t(($) => $.workbench.receiptId)} {entry.comment_id}
        </p>
      )}
      {entry.canCheck && !entry.busy && <p className="text-label">{t(($) => $.workbench.receiptOnly)}</p>}
      {entry.canApprove && (
        <label className="flex cursor-pointer items-center gap-2 border-t pt-3 text-label">
          <Checkbox
            checked={checked}
            disabled={disabled}
            onCheckedChange={(value) => setChecked(value === true)}
          />
          {t(($) => $.workbench.approveTick)}
        </label>
      )}
      {(entry.canApprove || entry.canWithdraw || entry.canCheck) && (
        <div className="flex flex-wrap justify-end gap-2">
          {entry.canWithdraw && (
            <Button size="sm" variant="outline" onClick={() => decide("withdraw")} disabled={disabled}>
              {t(($) => $.workbench.withdraw)}
            </Button>
          )}
          {entry.canCheck && (
            <Button size="sm" variant="outline" onClick={() => decide("check")} disabled={disabled}>
              {t(($) => $.workbench.check)}
            </Button>
          )}
          {entry.canApprove && (
            <Button size="sm" onClick={() => decide("approve")} disabled={!checked || disabled}>
              <Send />
              {t(($) => $.workbench.approve)}
            </Button>
          )}
        </div>
      )}
    </article>
  );
}

export function DeliveryPage({ wsId, board, offline }: Props & { board: WorkbenchBoard }) {
  const { t } = useT("layout");
  const paths = useWorkspacePaths();
  const query = useQuery({
    ...workbenchDeliveryOptions(wsId),
    refetchInterval: (current) => (current.state.data?.entries.some((entry) => entry.busy) ? 1_500 : 15_000),
  });
  const data = query.data;
  if (!data) return <LoadState failed={query.isError} retry={query.refetch} />;
  const disabled = offline || query.isError;
  const active = data.entries.filter((entry) => entry.canApprove || entry.busy || entry.canCheck);
  const history = data.entries.filter((entry) => !entry.canApprove && !entry.busy && !entry.canCheck);
  return (
    <div className="grid gap-6 @4xl:grid-cols-[minmax(0,1.4fr)_minmax(18rem,1fr)]">
      <section className="min-w-0 space-y-4">
        <h2 className="text-title font-semibold">{t(($) => $.workbench.receipts)}</h2>
        {query.isError && <p role="alert">{t(($) => $.workbench.offline)}</p>}
        {active.map((entry) => (
          <Receipt key={entry.signature + entry.id} entry={entry} wsId={wsId} offline={disabled} />
        ))}
        {!data.tested && !data.entries.some((entry) => entry.kind === "test" && active.includes(entry)) && (
          <TestPreview wsId={wsId} offline={disabled} sample={data.sample} />
        )}
        {data.tested && (
          <p className="flex items-center gap-2 text-label text-muted-foreground">
            <CheckCircle2 className="size-4 text-success" />
            {t(($) => $.workbench.gatePassed)}
          </p>
        )}
        {history.map((entry) => (
          <details className="space-y-3 border-t pt-3" key={entry.id}>
            <summary className="cursor-pointer text-label">
              {entry.code} · {entry.edition} · {entry.status} {entry.title}
            </summary>
            <Receipt entry={entry} wsId={wsId} offline={disabled} />
          </details>
        ))}
      </section>
      <section className="space-y-4">
        <h2 className="text-title-sm font-semibold">{t(($) => $.workbench.designQueue)}</h2>
        {board.snapshot.cards
          .filter((item) => item.pilot)
          .map((item) => (
            <div key={item.key} className="space-y-2 border-b pb-4">
              <AppLink
                href={paths.workbench("delivery", item.key)}
                className="flex items-start justify-between gap-3 hover:underline"
              >
                <span>{item.title}</span>
                <ChevronRight className="size-4 shrink-0" />
              </AppLink>
              <p className="text-label text-muted-foreground">
                {item.code} · {item.edition} · {item.label}
              </p>
              {item.question && (
                <p className="flex items-start gap-2 text-label">
                  <AlertCircle className="size-4 shrink-0 text-warning" />
                  {item.question}
                </p>
              )}
              {data.tested && <PrepareDesign wsId={wsId} item={item} offline={disabled} />}
            </div>
          ))}
      </section>
    </div>
  );
}
