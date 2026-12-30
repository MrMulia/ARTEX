"use client";

import type { ReactNode } from "react";
import * as React from "react";

import { useQueryClient } from "@tanstack/react-query";
import { toast } from "sonner";

import { Button } from "@/components/ui/button";
import { intlLocale, t } from "@/i18n";
import { antigent, type Level } from "@/lib/antigent";
import { cn } from "@/lib/utils";

export const levelLabel: Record<Level, string> = {
  critical: t("Critical"),
  high: t("High"),
  medium: t("Medium"),
  low: t("Low"),
};

// One accent, in three strengths, instead of a colour per level.
const levelFill: Record<Level, string> = {
  critical: "bg-signal",
  high: "bg-signal/55",
  medium: "bg-signal/25",
  low: "bg-muted-foreground/20",
};

export function PageShell({ title, lead, actions, children }: PageShellProps) {
  return (
    <div className="mx-auto flex w-full max-w-5xl flex-1 flex-col gap-8 pt-2 pb-16">
      <div className="flex flex-wrap items-start justify-between gap-4">
        <div className="min-w-0">
          <h1 className="font-semibold text-2xl tracking-tight">{title}</h1>
          <p className="mt-1 max-w-prose text-muted-foreground text-sm">{lead}</p>
        </div>
        {actions && <div className="flex shrink-0 items-center gap-2">{actions}</div>}
      </div>
      {children}
    </div>
  );
}

interface PageShellProps {
  readonly title: string;
  readonly lead: string;
  readonly actions?: ReactNode;
  readonly children: ReactNode;
}

export function SectionTitle({ children }: { readonly children: ReactNode }) {
  return <h2 className="mb-2 font-medium text-muted-foreground text-xs">{children}</h2>;
}

export function ScoreBar({ score, level, className }: { score: number; level: Level; className?: string }) {
  return (
    <div className={cn("flex items-center gap-2.5", className)}>
      <span className="w-6 text-end font-medium text-sm tabular-nums">{Math.round(score)}</span>
      <span className="h-1 w-12 overflow-hidden rounded-full bg-muted" aria-hidden>
        <span className={cn("block h-full rounded-full", levelFill[level])} style={{ width: `${score}%` }} />
      </span>
    </div>
  );
}

export function LoadState({ error, retry }: { readonly error?: Error | null; readonly retry?: () => void }) {
  if (!error) return <p className="py-16 text-center text-muted-foreground text-sm">{t("Loading…")}</p>;
  return (
    <div role="alert" className="flex flex-col items-center gap-3 py-16 text-center text-sm">
      <p>{error.message}</p>
      {retry && (
        <Button variant="outline" size="sm" onClick={retry}>
          {t("Try again")}
        </Button>
      )}
    </div>
  );
}

// useAction runs one change, reports it and reloads what the screens show.
export function useAction() {
  const client = useQueryClient();
  const [busy, setBusy] = React.useState(false);
  const run = async (work: () => Promise<unknown>, done: string) => {
    setBusy(true);
    try {
      await work();
      await client.invalidateQueries({ queryKey: ["antigent"] });
      toast.success(done);
      return true;
    } catch (reason) {
      toast.error((reason as Error)?.message ?? String(reason));
      return false;
    } finally {
      setBusy(false);
    }
  };
  return { busy, run };
}

export function EmptyOntology() {
  const { busy, run } = useAction();
  return (
    <div className="flex flex-col items-center gap-4 rounded-xl border border-dashed px-6 py-16 text-center">
      <div className="max-w-md">
        <p className="font-medium">{t("Nothing is known about your environment yet")}</p>
        <p className="mt-1 text-muted-foreground text-sm">
          {t("Import your assets under Critical assets, or look around with a fictional hospital first.")}
        </p>
      </div>
      <Button disabled={busy} onClick={() => run(antigent.loadDemo, t("The example hospital is loaded"))}>
        {t("Load the example hospital")}
      </Button>
    </div>
  );
}

const units: [Intl.RelativeTimeFormatUnit, number][] = [
  ["day", 86400],
  ["hour", 3600],
  ["minute", 60],
];

export function ago(iso: string): string {
  const seconds = (Date.now() - new Date(iso).getTime()) / 1000;
  if (!Number.isFinite(seconds)) return "";
  const format = new Intl.RelativeTimeFormat(intlLocale, { numeric: "auto" });
  for (const [unit, size] of units) if (seconds >= size) return format.format(-Math.floor(seconds / size), unit);
  return t("just now");
}

export const stepLabel: Record<string, string> = {
  public_exploit: t("Uses a flaw from outside"),
  phishing: t("Tricks a person"),
  remote_exploit: t("Uses a flaw inside"),
  credential_theft: t("Collects a login"),
  valid_account: t("Signs in with it"),
  data_access: t("Opens the data"),
  discovery: t("Looks around"),
};
