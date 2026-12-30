"use client";

import * as React from "react";

import { useQuery } from "@tanstack/react-query";
import { ChevronRight, Scissors } from "lucide-react";

import { EmptyOntology, LoadState, PageShell, SectionTitle, stepLabel, useAction } from "@/components/antigent/bits";
import { Button } from "@/components/ui/button";
import { Sheet, SheetContent, SheetDescription, SheetHeader, SheetTitle } from "@/components/ui/sheet";
import { t } from "@/i18n";
import { antigent, type MirrorPath, type MirrorVerdict } from "@/lib/antigent";
import { cn } from "@/lib/utils";

function Chain({ path }: { readonly path: MirrorPath }) {
  return (
    <span className="mt-1.5 flex flex-wrap items-center gap-x-1 gap-y-1 text-muted-foreground text-sm">
      {path.steps.map((step, index) => (
        <React.Fragment key={`${step.kind}-${step.from_id}-${step.to_id}`}>
          {index > 0 && <ChevronRight className="size-3.5 shrink-0 opacity-50 rtl:rotate-180" aria-hidden />}
          <span className={cn(index === path.break.step && "text-signal")}>{step.to}</span>
        </React.Fragment>
      ))}
    </span>
  );
}

function PathSheet({ path, verdict, onClose }: PathSheetProps) {
  return (
    <Sheet open={path !== null} onOpenChange={(open) => !open && onClose()}>
      <SheetContent className="w-full gap-0 overflow-y-auto sm:max-w-lg">
        {path && (
          <>
            <SheetHeader className="p-6 pb-4">
              <SheetTitle className="text-lg">
                {t("From {entry} to {target}", { entry: path.entry, target: path.target })}
              </SheetTitle>
              <SheetDescription>{path.target_why}</SheetDescription>
            </SheetHeader>
            <div className="flex flex-col gap-7 px-6 pb-8">
              <ol className="flex flex-col">
                {path.steps.map((step, index) => {
                  const cut = index === path.break.step;
                  return (
                    <li
                      key={`${step.kind}-${step.from_id}-${step.to_id}`}
                      className="relative flex gap-4 pb-6 last:pb-0"
                    >
                      {index < path.steps.length - 1 && (
                        <span className="absolute start-[5px] top-4 bottom-0 w-px bg-border" aria-hidden />
                      )}
                      <span
                        className={cn(
                          "relative mt-1.5 size-[11px] shrink-0 rounded-full border-2 bg-background",
                          cut ? "border-signal" : "border-muted-foreground/40",
                        )}
                        aria-hidden
                      />
                      <div className="min-w-0 text-sm">
                        <p className="font-medium">
                          {stepLabel[step.kind] ?? step.kind}
                          <span className="ms-2 font-normal text-muted-foreground text-xs">{step.technique.id}</span>
                        </p>
                        <p className="mt-0.5 first-letter:uppercase">{step.how}</p>
                        <p className="mt-1.5 text-muted-foreground">
                          {t("Watch for: {what}", { what: step.evidence })}
                        </p>
                        {step.slowed_by.length > 0 && (
                          <p className="mt-1 text-muted-foreground">
                            {t("Slowed by {what}", { what: step.slowed_by.join(", ") })}
                          </p>
                        )}
                        {cut && (
                          <p className="mt-2.5 flex gap-2 rounded-lg bg-signal/10 px-3 py-2">
                            <Scissors className="mt-0.5 size-3.5 shrink-0 text-signal" aria-hidden />
                            <span className="first-letter:uppercase">{path.break.control}</span>
                          </p>
                        )}
                      </div>
                    </li>
                  );
                })}
              </ol>
              {path.also_from.length > 0 && (
                <section>
                  <SectionTitle>{t("Harder ways to the same target")}</SectionTitle>
                  <p className="text-sm">{path.also_from.join(", ")}</p>
                </section>
              )}
              {verdict && (
                <section className="border-t pt-5 text-sm">
                  <SectionTitle>{t("What the model says")}</SectionTitle>
                  <p>{verdict.plausible ? t("A real attacker would try this.") : t("Not likely in practice.")}</p>
                  {verdict.likely_next && <p className="mt-2">{t("Next: {what}", { what: verdict.likely_next })}</p>}
                  {verdict.evidence.length > 0 && (
                    <ul className="mt-2 list-disc ps-4 text-muted-foreground">
                      {verdict.evidence.map((line) => (
                        <li key={line}>{line}</li>
                      ))}
                    </ul>
                  )}
                  {verdict.note && <p className="mt-2 text-muted-foreground">{verdict.note}</p>}
                </section>
              )}
            </div>
          </>
        )}
      </SheetContent>
    </Sheet>
  );
}

interface PathSheetProps {
  readonly path: MirrorPath | null;
  readonly verdict?: MirrorVerdict;
  readonly onClose: () => void;
}

export default function MirrorPage() {
  const query = useQuery({ queryKey: ["antigent", "mirror"], queryFn: antigent.mirror });
  const home = useQuery({ queryKey: ["antigent", "home"], queryFn: antigent.home });
  const [open, setOpen] = React.useState<number | null>(null);
  const { busy, run } = useAction();
  const data = query.data;
  const review = data && !data.stale ? data.run?.review : null;
  const verdictOf = (rank: number) => review?.verdicts.find((verdict) => verdict.rank === rank);
  return (
    <PageShell
      title={t("Mirror")}
      lead={t("How an attack would most likely go, worked out on a model of your environment. No system is touched.")}
      actions={
        data && data.paths.length > 0 ? (
          <Button
            size="sm"
            variant="outline"
            disabled={busy}
            onClick={() => run(antigent.review, t("The review is ready"))}
          >
            {busy ? t("Reading the paths…") : t("Ask a model to review")}
          </Button>
        ) : null
      }
    >
      {!data ? (
        <LoadState error={query.error} retry={() => query.refetch()} />
      ) : data.paths.length === 0 ? (
        home.data?.empty === false ? (
          <p className="border-y py-6 text-muted-foreground text-sm">
            {t(
              "No way from outside to a critical asset is known. Record weaknesses, accounts and connections to check again.",
            )}
          </p>
        ) : (
          <EmptyOntology />
        )
      ) : (
        <>
          {review && (
            <p className="max-w-prose text-sm">
              {review.summary}{" "}
              <span className="text-muted-foreground">
                {t("Reviewed by {name}. Names were hidden from it.", { name: data.run?.reviewer ?? "" })}
              </span>
            </p>
          )}
          <ol className="divide-y border-y">
            {data.paths.map((path) => (
              <li key={path.rank}>
                <button
                  type="button"
                  onClick={() => setOpen(path.rank)}
                  className="flex w-full items-start gap-5 py-4 text-start transition-colors hover:bg-muted/50"
                >
                  <span className="w-4 pt-px text-end text-muted-foreground text-sm tabular-nums">{path.rank}</span>
                  <span className="min-w-0 flex-1">
                    <span className="font-medium text-sm">
                      {path.reaches.map((reached) => reached.name).join(", ")}
                    </span>
                    {verdictOf(path.rank)?.plausible === false && (
                      <span className="ms-2 text-muted-foreground text-xs">{t("doubted by the model")}</span>
                    )}
                    <Chain path={path} />
                  </span>
                </button>
              </li>
            ))}
          </ol>
          <p className="-mt-5 text-muted-foreground text-xs">
            {t(
              "The order is a judgement of effort and damage, not a probability. The coloured step is where one fix cuts the most paths.",
            )}
          </p>
          <section>
            <SectionTitle>{t("Where bait would meet the attacker")}</SectionTitle>
            <ul className="divide-y border-y text-sm">
              {data.bait.map((bait) => (
                <li key={`${bait.kind}-${bait.place}`} className="flex flex-wrap justify-between gap-x-6 gap-y-1 py-3">
                  <span>
                    {bait.kind === "credential"
                      ? t("A planted login on {place}", { place: bait.place })
                      : t("A decoy beside {place}", { place: bait.place })}
                  </span>
                  <span className="text-muted-foreground">{t("paths: {count}", { count: bait.paths })}</span>
                </li>
              ))}
            </ul>
          </section>
        </>
      )}
      <PathSheet
        path={data?.paths.find((path) => path.rank === open) ?? null}
        verdict={open !== null ? verdictOf(open) : undefined}
        onClose={() => setOpen(null)}
      />
    </PageShell>
  );
}
