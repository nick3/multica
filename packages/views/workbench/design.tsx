"use client";

import { useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { workbenchDocumentOptions, type WorkbenchDetail } from "@multica/core/workbench";
import { FileText, Maximize2, MessageSquare } from "@multica/ui/icons";
import { Button } from "@multica/ui/components/ui/button";
import { Dialog, DialogContent, DialogTitle } from "@multica/ui/components/ui/dialog";
import { useT } from "../i18n";
import { External, LoadState, PreviewImage, sourceUrl } from "./common";

type Resources = WorkbenchDetail["resources"];
type Frame = Resources["boards"][number];
type Props = { wsId: string; data: WorkbenchDetail };

function Drawing({ wsId, frame, original }: { wsId: string; frame: Frame; original: boolean }) {
  const { t } = useT("layout");
  const [enlarged, setEnlarged] = useState(false);
  const [actual, setActual] = useState(false);
  const path = original ? frame.original : frame.image;
  const link = original ? frame.source : frame.url;
  const label = original ? t(($) => $.workbench.original) : t(($) => $.workbench.candidate);
  return (
    <figure className="min-w-0 space-y-2">
      <figcaption className="flex flex-wrap items-center justify-between gap-1 text-label">
        <span className="font-medium">{frame.name}</span>
        {frame.selected && <span className="text-caption text-success">{t(($) => $.workbench.selected)}</span>}
      </figcaption>
      {path && (
        <>
          <button
            type="button"
            className="group relative block w-full cursor-zoom-in overflow-hidden rounded-input border bg-muted focus-visible:outline-ring"
            aria-label={`${t(($) => $.workbench.viewImage)} · ${frame.name} · ${label}`}
            onClick={() => setEnlarged(true)}
          >
            <PreviewImage
              key={path}
              path={path}
              label={frame.name}
              wsId={wsId}
              className="aspect-video w-full object-contain"
            />
            <span className="absolute right-2 bottom-2 rounded-button border bg-surface-raised p-1.5 group-hover:bg-muted">
              <Maximize2 className="size-3.5" />
            </span>
          </button>
          <Dialog open={enlarged} onOpenChange={setEnlarged}>
            <DialogContent className="flex h-[94%] flex-col overflow-hidden sm:max-w-[96%]">
              <DialogTitle className="pr-10">
                {frame.name} · {label}
              </DialogTitle>
              <div className="min-h-0 flex-1 overflow-auto bg-muted/50">
                <button
                  type="button"
                  aria-label={t(($) => $.workbench.viewImage)}
                  onClick={() => setActual(!actual)}
                  className={actual ? "block min-w-full cursor-zoom-out" : "block size-full cursor-zoom-in"}
                >
                  <PreviewImage
                    path={path}
                    label={frame.name}
                    wsId={wsId}
                    className={actual ? "max-w-none" : "size-full object-contain"}
                  />
                </button>
              </div>
              <External href={link}>{t(($) => $.workbench.figma)}</External>
            </DialogContent>
          </Dialog>
        </>
      )}
      <div className="flex flex-wrap gap-3 text-caption">
        <External href={frame.url}>{t(($) => $.workbench.candidate)}</External>
        <External href={frame.source}>{t(($) => $.workbench.original)}</External>
      </div>
    </figure>
  );
}

function Drawings({ wsId, resources }: { wsId: string; resources: Resources }) {
  const { t } = useT("layout");
  const [original, setOriginal] = useState(false);
  const choices = resources.boards.filter((frame) => frame.original);
  const other = resources.boards.filter((frame) => !frame.original);
  if (!resources.boards.length) return null;
  return (
    <section className="@container space-y-3">
      <div className="flex flex-wrap items-center gap-3">
        <h3 className="mr-auto font-semibold">{t(($) => $.workbench.compare)}</h3>
        {resources.prototype && <External href={resources.prototype}>{t(($) => $.workbench.prototype)}</External>}
        {!!choices.length && (
          <div className="flex rounded-button bg-muted p-0.5">
            <Button
              size="xs"
              variant={original ? "ghost" : "outline"}
              aria-pressed={!original}
              onClick={() => setOriginal(false)}
            >
              {t(($) => $.workbench.candidate)}
            </Button>
            <Button
              size="xs"
              variant={original ? "outline" : "ghost"}
              aria-pressed={original}
              onClick={() => setOriginal(true)}
            >
              {t(($) => $.workbench.original)}
            </Button>
          </div>
        )}
      </div>
      <div className="grid gap-4 @lg:grid-cols-2">
        {choices.map((frame) => (
          <Drawing key={frame.url} wsId={wsId} frame={frame} original={original} />
        ))}
      </div>
      {other.map((frame) => (
        <details key={frame.url} className="space-y-3 text-label">
          <summary className="cursor-pointer text-muted-foreground">{frame.name}</summary>
          <Drawing wsId={wsId} frame={frame} original={false} />
        </details>
      ))}
    </section>
  );
}

function Points({ title, rows }: { title: string; rows: string[] }) {
  if (!rows.length) return null;
  return (
    <details className="space-y-2 border-t pt-3">
      <summary className="cursor-pointer font-medium">
        {title} <span className="ml-1 text-caption text-muted-foreground">{rows.length}</span>
      </summary>
      <ul className="list-disc space-y-2 pl-5 leading-relaxed text-muted-foreground">
        {rows.map((row, index) => (
          <li key={index}>{row}</li>
        ))}
      </ul>
    </details>
  );
}

export function Design({ wsId, data }: Props) {
  const { t } = useT("layout");
  const { card, feedback, plan, review, resources } = data;
  const prior = resources.previous;
  return (
    <div className="space-y-5 wrap-anywhere">
      {feedback && (
        <p>
          <strong className="mr-2">{t(($) => $.workbench.ownerFeedback)}</strong>
          {feedback}
        </p>
      )}
      {prior && (
        <Points
          title={t(($) => $.workbench.previous, { edition: prior.edition })}
          rows={[prior.summary, ...prior.choices].filter(Boolean)}
        />
      )}
      {prior?.showingDesign && <p className="text-warning">{t(($) => $.workbench.oldDesign)}</p>}
      {plan.summary && <p className="leading-relaxed">{plan.summary}</p>}
      <Drawings wsId={wsId} resources={resources} />
      {review.summary && (
        <section className="space-y-2 border-t pt-4">
          <h3 className="font-semibold">{t(($) => $.workbench.reviewCheck)}</h3>
          <p className="leading-relaxed">{review.summary}</p>
          {review.problems.map((row) => (
            <p className="text-destructive" key={row}>
              {row}
            </p>
          ))}
          <Points title={t(($) => $.workbench.checks)} rows={review.checked} />
        </section>
      )}
      <Points title={t(($) => $.workbench.requirements)} rows={plan.requirements} />
      <Points title={t(($) => $.workbench.layout)} rows={plan.layout} />
      <Points title={t(($) => $.workbench.assumptions)} rows={plan.assumptions} />
      {!card.canReply && <Points title={t(($) => $.workbench.checks)} rows={plan.checks} />}
      {plan.preview && <Points title={t(($) => $.workbench.preview)} rows={[plan.preview]} />}
      {!plan.summary && !review.summary && <Sources wsId={wsId} data={data} />}
    </div>
  );
}

function Document({ wsId, code, index }: { wsId: string; code: string; index: number }) {
  const query = useQuery(workbenchDocumentOptions(wsId, code, index));
  if (!query.data) return <LoadState failed={query.isError} retry={query.refetch} />;
  return (
    <pre className="text-label leading-relaxed whitespace-pre-wrap wrap-anywhere select-text">
      {query.data.content}
    </pre>
  );
}

export function Sources({ wsId, data }: Props) {
  const { t } = useT("layout");
  const [doc, setDoc] = useState<number | null>(null);
  const { resources, card } = data;
  return (
    <div className="space-y-5 wrap-anywhere">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <h3 className="font-semibold">{t(($) => $.workbench.sourceTitle)}</h3>
        <External href={sourceUrl(card.code)}>{t(($) => $.workbench.origin)}</External>
      </div>
      <p className="leading-relaxed whitespace-pre-wrap select-text">{resources.description}</p>
      {!!resources.attachments && (
        <p className="text-label text-muted-foreground">
          {t(($) => $.workbench.images, { count: resources.attachments })}
        </p>
      )}
      {card.gap && <p className="text-label text-warning">{t(($) => $.workbench.gap)}</p>}
      {!!resources.related.length && (
        <section className="space-y-2">
          <h3 className="font-semibold">{t(($) => $.workbench.related)}</h3>
          {resources.related.map((item, index) => (
            <div key={index}>
              <External href={sourceUrl(item.code)}>
                {item.code} · {item.title}
              </External>
            </div>
          ))}
        </section>
      )}
      {!!resources.docs.length && (
        <section className="space-y-2">
          <h3 className="font-semibold">{t(($) => $.workbench.documents)}</h3>
          {resources.docs.map((name, index) => (
            <div key={index}>
              <Button
                variant="outline"
                className="h-auto max-w-full py-1 text-left whitespace-normal"
                size="sm"
                onClick={() => setDoc(index)}
              >
                <FileText />
                {name}
              </Button>
            </div>
          ))}
          <Dialog
            open={doc !== null}
            onOpenChange={(open) => {
              if (!open) setDoc(null);
            }}
          >
            <DialogContent className="sm:max-w-3xl">
              <DialogTitle className="pr-8">{doc !== null && resources.docs[doc]}</DialogTitle>
              {doc !== null && <Document wsId={wsId} code={card.code} index={doc} />}
            </DialogContent>
          </Dialog>
        </section>
      )}
      {!!resources.figma.length && (
        <section className="space-y-2">
          <h3 className="font-semibold">{t(($) => $.workbench.links)}</h3>
          {resources.figma.map((url, index) => (
            <div key={url}>
              <External href={url}>
                {t(($) => $.workbench.figma)} · {index + 1}
              </External>
            </div>
          ))}
        </section>
      )}
      {!!resources.history.length && (
        <section className="space-y-2">
          <h3 className="font-semibold">{t(($) => $.workbench.historyThread)}</h3>
          {resources.history.map((id, index) => (
            <div key={id}>
              <External href={`codex://threads/${id}`}>
                <MessageSquare className="size-3.5" />
                {t(($) => $.workbench.openThread)} · {index + 1}
              </External>
            </div>
          ))}
        </section>
      )}
    </div>
  );
}
