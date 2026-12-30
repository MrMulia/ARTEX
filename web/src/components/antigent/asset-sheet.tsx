"use client";

import { useQuery } from "@tanstack/react-query";
import { BadgeCheck } from "lucide-react";

import { Button } from "@/components/ui/button";
import { Sheet, SheetContent, SheetDescription, SheetHeader, SheetTitle } from "@/components/ui/sheet";
import { t } from "@/i18n";
import { antigent, type OntologyLink } from "@/lib/antigent";

import { ago, LoadState, levelLabel, SectionTitle, useAction } from "./bits";

// Each link type in words, read from the asset's side.
const linkLabel: Record<string, string> = {
  "in runs_on": t("Runs here"),
  "out runs_on": t("Runs on"),
  "out stores": t("Holds"),
  "out classified_as": t("Classified as"),
  "out supports": t("Supports"),
  "in can_access": t("Who can sign in"),
  "out reaches": t("Can connect to"),
  "in reaches": t("Can be reached from"),
  "out protected_by": t("Protected by"),
  "out affected_by": t("Weaknesses"),
};

export function AssetSheet({ id, onClose }: { readonly id: number | null; readonly onClose: () => void }) {
  const query = useQuery({
    queryKey: ["antigent", "object", id],
    queryFn: () => antigent.object(id as number),
    enabled: id !== null,
  });
  const { busy, run } = useAction();
  const detail = query.data;
  const groups = new Map<string, OntologyLink[]>();
  for (const link of detail?.object.links ?? []) {
    const key = `${link.direction} ${link.link}`;
    groups.set(key, [...(groups.get(key) ?? []), link]);
  }
  const score = detail?.criticality;
  return (
    <Sheet open={id !== null} onOpenChange={(open) => !open && onClose()}>
      <SheetContent className="w-full gap-0 overflow-y-auto sm:max-w-md">
        <SheetHeader className="p-6 pb-4">
          <SheetTitle className="text-lg">{detail?.object.name ?? t("Loading…")}</SheetTitle>
          <SheetDescription>{score ? score.why : detail?.object.key}</SheetDescription>
        </SheetHeader>
        {!detail ? (
          <LoadState error={query.error} retry={() => query.refetch()} />
        ) : (
          <div className="flex flex-col gap-7 px-6 pb-8">
            {score && (
              <section>
                <div className="mb-3 flex items-baseline gap-2">
                  <span className="font-semibold text-3xl tabular-nums">{Math.round(score.score)}</span>
                  <span className="text-muted-foreground text-sm">{levelLabel[score.level]}</span>
                </div>
                <ul className="flex flex-col gap-2 text-sm">
                  {(score.reasons ?? []).map((reason) => (
                    <li key={reason.factor} className="flex justify-between gap-4">
                      <span>{reason.text}</span>
                      <span className="shrink-0 text-muted-foreground tabular-nums">+{reason.points}</span>
                    </li>
                  ))}
                </ul>
                {score.unknown.length > 0 && (
                  <p className="mt-3 text-muted-foreground text-xs">
                    {t("Not recorded, so assumed: {what}", { what: score.unknown.join(", ") })}
                  </p>
                )}
              </section>
            )}
            {[...groups].map(([key, links]) => (
              <section key={key}>
                <SectionTitle>{linkLabel[key] ?? key}</SectionTitle>
                <p className="text-sm">{links.map((link) => link.name).join(", ")}</p>
              </section>
            ))}
            <section className="flex items-center justify-between gap-4 border-t pt-5">
              <p className="text-muted-foreground text-xs">
                {detail.object.certified
                  ? t("Confirmed by {name}", { name: detail.object.certified_by ?? "" })
                  : t("From {source}, not confirmed by a person", { source: detail.object.source })}
                <br />
                {t("Last seen {when}", { when: ago(detail.object.last_seen) })}
              </p>
              <Button
                size="sm"
                variant={detail.object.certified ? "outline" : "default"}
                disabled={busy}
                onClick={() =>
                  run(
                    () => antigent.certify(detail.object.id, !detail.object.certified),
                    detail.object.certified ? t("Confirmation withdrawn") : t("Confirmed"),
                  )
                }
              >
                {!detail.object.certified && <BadgeCheck data-icon="inline-start" />}
                {detail.object.certified ? t("Withdraw") : t("Confirm")}
              </Button>
            </section>
          </div>
        )}
      </SheetContent>
    </Sheet>
  );
}
