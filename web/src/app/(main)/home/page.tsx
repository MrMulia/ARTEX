"use client";

import * as React from "react";

import Link from "next/link";

import { useQuery } from "@tanstack/react-query";
import { ArrowRight } from "lucide-react";

import { AssetSheet } from "@/components/antigent/asset-sheet";
import {
  ago,
  EmptyOntology,
  LoadState,
  PageShell,
  ScoreBar,
  SectionTitle,
  useAction,
} from "@/components/antigent/bits";
import { Button } from "@/components/ui/button";
import { t } from "@/i18n";
import { antigent, type HomeResponse } from "@/lib/antigent";
import { api } from "@/lib/api";
import { formatTokens } from "@/lib/format";
import { POLL } from "@/lib/query/client";

const POLL_MS = 15_000;

function changeText(change: HomeResponse["changes"][number]): string {
  const what = change.count > 1 ? t("{count} objects", { count: change.count }) : change.name;
  switch (change.action) {
    case "created":
      return t("{what} added from {source}", { what, source: change.source });
    case "updated":
      return t("{what} updated from {source}", { what, source: change.source });
    case "certified":
      return t("{actor} confirmed {what}", { actor: change.actor, what });
    case "deleted":
      return t("{actor} removed {what}", { actor: change.actor, what });
    default:
      return t("{actor} changed {what}", { actor: change.actor, what });
  }
}

function Proposals() {
  const query = useQuery({ queryKey: ["antigent", "proposals"], queryFn: antigent.proposals });
  const { busy, run } = useAction();
  return (
    <>
      {(query.data ?? []).slice(0, 5).map((proposal) => {
        const names = [
          ...(proposal.content.objects ?? []).map((object) => object.name || object.key),
          ...(proposal.content.links ?? []).map((link) => `${link.from} → ${link.to}`),
        ];
        return (
          <li key={proposal.id} className="flex items-center gap-4 py-3.5">
            <div className="min-w-0 flex-1 text-sm">
              <p className="font-medium">{t("Add {what}?", { what: names.slice(0, 3).join(", ") })}</p>
              <p className="text-muted-foreground">
                {proposal.reason} · {proposal.proposed_by}
              </p>
            </div>
            <Button
              size="sm"
              variant="ghost"
              disabled={busy}
              onClick={() => run(() => antigent.decide(proposal.id, false), t("Rejected"))}
            >
              {t("Reject")}
            </Button>
            <Button
              size="sm"
              variant="outline"
              disabled={busy}
              onClick={() => run(() => antigent.decide(proposal.id, true), t("Accepted"))}
            >
              {t("Accept")}
            </Button>
          </li>
        );
      })}
    </>
  );
}

function Need({ href, text, hint }: { readonly href: string; readonly text: string; readonly hint: string }) {
  return (
    <li>
      <Link
        prefetch={false}
        href={href}
        className="group flex items-center gap-4 py-3.5 text-sm transition-colors hover:bg-muted/50"
      >
        <span className="min-w-0 flex-1">
          <span className="block font-medium">{text}</span>
          <span className="block text-muted-foreground">{hint}</span>
        </span>
        <ArrowRight className="size-4 shrink-0 text-muted-foreground transition-transform group-hover:translate-x-0.5" />
      </Link>
    </li>
  );
}

export default function HomePage() {
  const query = useQuery({ queryKey: ["antigent", "home"], queryFn: antigent.home, refetchInterval: POLL_MS, ...POLL });
  const approvals = useQuery({
    queryKey: ["antigent", "approvals"],
    queryFn: api.interceptPendingCount,
    refetchInterval: POLL_MS,
    ...POLL,
  });
  const [open, setOpen] = React.useState<number | null>(null);
  const data = query.data;
  const waiting = approvals.data ?? 0;

  if (!data) {
    return (
      <PageShell title={t("Home")} lead={t("What needs you, what changed, what it cost.")}>
        <LoadState error={query.error} retry={() => query.refetch()} />
      </PageShell>
    );
  }
  const quiet = waiting + data.proposals + data.catches_today + data.uncertified + data.unknown_exposure === 0;
  const perDecision = data.cost.decisions > 0 ? Math.round(data.cost.tokens / data.cost.decisions) : null;
  return (
    <PageShell title={t("Home")} lead={t("What needs you, what changed, what it cost.")}>
      {data.empty ? (
        <EmptyOntology />
      ) : (
        <>
          {data.best_fix && (
            <section className="rounded-xl border p-6">
              <SectionTitle>{t("The one fix that helps most")}</SectionTitle>
              <p className="max-w-2xl font-medium text-lg leading-snug first-letter:uppercase">
                {data.best_fix.break.control}
              </p>
              <p className="mt-2 text-muted-foreground text-sm">
                {t("It cuts {cut} of the {total} most likely attack paths.", {
                  cut: data.best_fix.break.paths_cut,
                  total: data.paths,
                })}{" "}
                <Link prefetch={false} href="/mirror" className="text-foreground underline underline-offset-4">
                  {t("See the paths")}
                </Link>
              </p>
            </section>
          )}
          <section>
            <SectionTitle>{t("Needs you")}</SectionTitle>
            {quiet ? (
              <p className="border-y py-3.5 text-muted-foreground text-sm">{t("Nothing is waiting for you.")}</p>
            ) : (
              <ul className="divide-y border-y">
                {waiting > 0 && (
                  <Need
                    href="/system/intercept/approvals"
                    text={t("Actions waiting for approval: {count}", { count: waiting })}
                    hint={t("An agent stopped and asks before it goes on")}
                  />
                )}
                {data.catches_today > 0 && (
                  <Need
                    href="/tank"
                    text={t("Took the bait today: {count}", { count: data.catches_today })}
                    hint={t("See what they looked for")}
                  />
                )}
                {data.proposals > 0 && <Proposals />}
                {data.uncertified > 0 && (
                  <Need
                    href="/critical"
                    text={t("Important assets not confirmed: {count}", { count: data.uncertified })}
                    hint={t("The scores rest on data no person has checked")}
                  />
                )}
                {data.unknown_exposure > 0 && (
                  <Need
                    href="/critical"
                    text={t("Assets without a recorded exposure: {count}", { count: data.unknown_exposure })}
                    hint={t("Record from where they can be reached")}
                  />
                )}
              </ul>
            )}
          </section>
          <div className="grid gap-8 md:grid-cols-2">
            <section>
              <SectionTitle>{t("Most critical")}</SectionTitle>
              <ul className="divide-y border-y">
                {data.critical.map((asset) => (
                  <li key={asset.object_id}>
                    <button
                      type="button"
                      onClick={() => setOpen(asset.object_id)}
                      className="flex w-full items-center gap-4 py-3 text-start text-sm transition-colors hover:bg-muted/50"
                    >
                      <ScoreBar score={asset.score} level={asset.level} />
                      <span className="truncate">{asset.name}</span>
                    </button>
                  </li>
                ))}
              </ul>
            </section>
            <section>
              <SectionTitle>{t("What changed")}</SectionTitle>
              <ul className="divide-y border-y">
                {data.changes.slice(0, 3).map((change) => (
                  <li key={`${change.at}-${change.action}`} className="flex justify-between gap-4 py-3 text-sm">
                    <span className="min-w-0 truncate">{changeText(change)}</span>
                    <span className="shrink-0 text-muted-foreground">{ago(change.at)}</span>
                  </li>
                ))}
              </ul>
            </section>
          </div>
        </>
      )}
      <p className="text-muted-foreground text-xs">
        {t("Last {days} days: {tokens} model tokens, {decisions} decisions by people", {
          days: data.cost.days,
          tokens: formatTokens(data.cost.tokens),
          decisions: data.cost.decisions,
        })}
        {perDecision !== null && <> · {t("{tokens} tokens per decision", { tokens: formatTokens(perDecision) })}</>}
      </p>
      <AssetSheet id={open} onClose={() => setOpen(null)} />
    </PageShell>
  );
}
