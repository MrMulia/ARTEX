"use client";

import * as React from "react";

import { useQuery } from "@tanstack/react-query";
import { Download } from "lucide-react";
import { toast } from "sonner";

import { ago, LoadState, PageShell, SectionTitle, stepLabel } from "@/components/antigent/bits";
import { Button } from "@/components/ui/button";
import { Sheet, SheetContent, SheetDescription, SheetHeader, SheetTitle } from "@/components/ui/sheet";
import { t } from "@/i18n";
import { antigent, type TankCatch } from "@/lib/antigent";
import { formatDurationMs, formatTokens } from "@/lib/format";
import { POLL } from "@/lib/query/client";
import { cn } from "@/lib/utils";

const POLL_MS = 3000;
// A tank reports every 3 seconds; after this it counts as gone.
const SILENT_MS = 30_000;

const tokens = (item: { tokens_served: number; tokens_reread: number }) =>
  item.tokens_served === item.tokens_reread
    ? `≈ ${formatTokens(item.tokens_served)}`
    : `≈ ${formatTokens(item.tokens_served)} – ${formatTokens(item.tokens_reread)}`;

const names = (kinds: string[]) => kinds.map((kind) => stepLabel[kind] ?? kind).join(", ");

function savePlan(plan: unknown) {
  const url = URL.createObjectURL(new Blob([JSON.stringify(plan, null, 2)], { type: "application/json" }));
  const link = document.createElement("a");
  link.href = url;
  link.download = "tank-plan.json";
  link.click();
  URL.revokeObjectURL(url);
}

function Lesson({ lesson }: { readonly lesson: TankCatch["lesson"] }) {
  if (!lesson.target) return <p className="text-muted-foreground">{t("It has not shown what it is after.")}</p>;
  return (
    <div className="flex flex-col gap-1.5">
      <p>
        {lesson.path_rank > 0
          ? t("It went for what resembles {target}, as path {rank} of the mirror predicts.", {
              target: lesson.target,
              rank: lesson.path_rank,
            })
          : t("It went for what resembles {target}. No predicted path leads there.", { target: lesson.target })}
      </p>
      {lesson.matched.length > 0 && <p>{t("As predicted: {what}", { what: names(lesson.matched) })}</p>}
      {lesson.surprise.length > 0 && <p>{t("Not predicted: {what}", { what: names(lesson.surprise) })}</p>}
      {lesson.missed.length > 0 && (
        <p className="text-muted-foreground">{t("Predicted, not seen: {what}", { what: names(lesson.missed) })}</p>
      )}
    </div>
  );
}

function CatchSheet({ item, onClose }: { readonly item: TankCatch | null; readonly onClose: () => void }) {
  return (
    <Sheet open={item !== null} onOpenChange={(open) => !open && onClose()}>
      <SheetContent className="w-full gap-0 overflow-y-auto sm:max-w-md">
        {item && (
          <>
            <SheetHeader className="p-6 pb-4">
              <SheetTitle className="text-lg">
                {item.bite === "planted_login"
                  ? t("Used a planted login")
                  : t("Opened {path}", { path: item.bite_path })}
              </SheetTitle>
              <SheetDescription className="break-words">
                {item.user_agent || t("No user agent")} · {t("visitor {id}", { id: item.client })}
              </SheetDescription>
            </SheetHeader>
            <div className="flex flex-col gap-7 px-6 pb-8 text-sm">
              <section>
                <SectionTitle>{t("Compared with the mirror")}</SectionTitle>
                <Lesson lesson={item.lesson} />
              </section>
              {item.suspicion.length > 0 && (
                <section>
                  <SectionTitle>{t("Also noticed")}</SectionTitle>
                  <p>{item.suspicion.join(", ")}</p>
                </section>
              )}
              <section>
                <SectionTitle>{t("First steps")}</SectionTitle>
                <ol className="divide-y border-y">
                  {item.trail.map((step, index) => (
                    <li key={`${step.at}-${index}`} className="flex justify-between gap-4 py-2">
                      <span className="min-w-0 break-all font-mono text-xs">{step.path}</span>
                      <span className="shrink-0 text-muted-foreground text-xs">
                        {stepLabel[step.kind] ?? step.kind}
                      </span>
                    </li>
                  ))}
                </ol>
              </section>
            </div>
          </>
        )}
      </SheetContent>
    </Sheet>
  );
}

export default function TankPage() {
  const query = useQuery({ queryKey: ["antigent", "tank"], queryFn: antigent.tank, refetchInterval: POLL_MS, ...POLL });
  const [open, setOpen] = React.useState<string | null>(null);
  const data = query.data;
  const live = data?.state ? Date.now() - new Date(data.state.reported_at).getTime() < SILENT_MS : false;
  const figures = data
    ? [
        [t("Caught"), String(data.totals.catches)],
        [t("Time held"), formatDurationMs(data.totals.held_ms)],
        [t("Tokens spent, estimated"), tokens(data.totals)],
      ]
    : [];
  return (
    <PageShell
      title={t("Fish tank")}
      lead={t("Whoever touches a decoy is moved into a world without an end, and shows what they are after.")}
      actions={
        <Button
          size="sm"
          variant="outline"
          onClick={() => antigent.tankPlan().then(savePlan, (reason: Error) => toast.error(reason.message))}
        >
          <Download data-icon="inline-start" />
          {t("Bait plan")}
        </Button>
      }
    >
      {!data ? (
        <LoadState error={query.error} retry={() => query.refetch()} />
      ) : (
        <>
          <p className="flex items-center gap-2 text-sm">
            <span className={cn("size-2 rounded-full", live ? "bg-signal" : "bg-muted-foreground/40")} aria-hidden />
            {!data.state
              ? t("No tank has reported yet.")
              : !live
                ? t("The tank is silent. Last sign {when}.", { when: ago(data.state.reported_at) })
                : data.state.mode === "enforce"
                  ? t("Live with {count} decoys. Whoever bites is diverted.", { count: data.state.decoys })
                  : t("Live with {count} decoys, watching only. No response is changed.", { count: data.state.decoys })}
          </p>
          {!data.state && (
            <div className="rounded-xl border border-dashed p-6 text-sm">
              <p className="font-medium">{t("Put a tank in front of one web application")}</p>
              <p className="mt-1 max-w-prose text-muted-foreground">
                {data.configured
                  ? t("Download the bait plan and start it. It begins by watching only.")
                  : t("Set ARTEX_TANK_SECRET for this server and the tank, then start it. It begins by watching only.")}
              </p>
              <pre className="mt-4 overflow-x-auto rounded-lg bg-muted px-4 py-3 font-mono text-xs">
                artex-tank --upstream http://127.0.0.1:3000 --plan tank-plan.json --panel http://127.0.0.1:8787
              </pre>
            </div>
          )}
          {data.catches.length > 0 && (
            <>
              <dl className="grid gap-6 sm:grid-cols-3">
                {figures.map(([label, value]) => (
                  <div key={label}>
                    <dt className="text-muted-foreground text-xs">{label}</dt>
                    <dd className="mt-1 font-semibold text-2xl tabular-nums tracking-tight">{value}</dd>
                  </div>
                ))}
              </dl>
              <section>
                <SectionTitle>{t("Catches")}</SectionTitle>
                <ul className="divide-y border-y">
                  {data.catches.map((item) => (
                    <li key={item.id}>
                      <button
                        type="button"
                        onClick={() => setOpen(item.id)}
                        className="flex w-full items-center gap-5 py-3.5 text-start text-sm transition-colors hover:bg-muted/50"
                      >
                        <span className="min-w-0 flex-1">
                          <span className="block font-medium">
                            {item.bite === "planted_login"
                              ? t("Used a planted login")
                              : t("Opened {path}", { path: item.bite_path })}
                          </span>
                          <span className="block truncate text-muted-foreground">
                            {item.lesson.target
                              ? t("After what resembles {target}", { target: item.lesson.target })
                              : item.user_agent}
                          </span>
                        </span>
                        <span className="shrink-0 text-end text-muted-foreground tabular-nums">
                          <span className="block">
                            {item.diverted ? t("pages: {count}", { count: item.pages }) : t("watched")}
                          </span>
                          <span className="block text-xs">{ago(item.last_seen)}</span>
                        </span>
                      </button>
                    </li>
                  ))}
                </ul>
              </section>
              <p className="-mt-5 text-muted-foreground text-xs">
                {t(
                  "The token range is an estimate: each page read once, up to the whole history read again at every step.",
                )}
              </p>
            </>
          )}
        </>
      )}
      <CatchSheet item={data?.catches.find((item) => item.id === open) ?? null} onClose={() => setOpen(null)} />
    </PageShell>
  );
}
