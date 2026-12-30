"use client";

import * as React from "react";

import { useQuery } from "@tanstack/react-query";
import { BadgeCheck, Plus } from "lucide-react";

import { AssetMap } from "@/components/antigent/asset-map";
import { AssetSheet } from "@/components/antigent/asset-sheet";
import {
  EmptyOntology,
  LoadState,
  levelLabel,
  PageShell,
  ScoreBar,
  SectionTitle,
  useAction,
} from "@/components/antigent/bits";
import { Button } from "@/components/ui/button";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu";
import { t } from "@/i18n";
import { antigent, type Level } from "@/lib/antigent";

const levels: Level[] = ["critical", "high", "medium", "low"];

export default function CriticalPage() {
  const query = useQuery({ queryKey: ["antigent", "critical"], queryFn: antigent.critical });
  const [view, setView] = React.useState<"list" | "map">("list");
  const [open, setOpen] = React.useState<number | null>(null);
  const [showLow, setShowLow] = React.useState(false);
  const file = React.useRef<HTMLInputElement>(null);
  const { busy, run } = useAction();
  const data = query.data;

  const actions = (
    <>
      {data && data.total > 0 && (
        <div className="flex rounded-lg border p-0.5">
          {(["list", "map"] as const).map((name) => (
            <Button
              key={name}
              size="sm"
              variant={view === name ? "secondary" : "ghost"}
              className="h-7"
              aria-pressed={view === name}
              onClick={() => setView(name)}
            >
              {name === "list" ? t("List") : t("Map")}
            </Button>
          ))}
        </div>
      )}
      <DropdownMenu>
        <DropdownMenuTrigger asChild>
          <Button size="sm" variant="outline" disabled={busy}>
            <Plus data-icon="inline-start" />
            {t("Add data")}
          </Button>
        </DropdownMenuTrigger>
        <DropdownMenuContent align="end" className="w-56">
          <DropdownMenuItem onSelect={() => file.current?.click()}>{t("Import CSV or JSON")}</DropdownMenuItem>
          <DropdownMenuItem onSelect={() => run(antigent.syncInventory, t("The inventory was read"))}>
            {t("Read the ARTEX inventory")}
          </DropdownMenuItem>
        </DropdownMenuContent>
      </DropdownMenu>
      <input
        ref={file}
        type="file"
        accept=".csv,.json"
        className="hidden"
        aria-label={t("Import CSV or JSON")}
        onChange={(event) => {
          const picked = event.target.files?.[0];
          event.target.value = "";
          if (picked) void run(() => antigent.importFile(picked), t("{name} was imported", { name: picked.name }));
        }}
      />
    </>
  );

  return (
    <PageShell title={t("Critical assets")} lead={t("What would hurt most to lose, and why.")} actions={actions}>
      {!data ? (
        <LoadState error={query.error} retry={() => query.refetch()} />
      ) : data.total === 0 ? (
        <EmptyOntology />
      ) : view === "map" ? (
        <AssetMap data={data} onOpen={setOpen} />
      ) : (
        levels.map((level) => {
          const assets = data.assets.filter((asset) => asset.level === level);
          if (assets.length === 0) return null;
          const folded = level === "low" && !showLow;
          return (
            <section key={level}>
              <SectionTitle>
                {levelLabel[level]} · {assets.length}
              </SectionTitle>
              {folded ? (
                <Button
                  variant="ghost"
                  size="sm"
                  className="-ms-2.5 text-muted-foreground"
                  onClick={() => setShowLow(true)}
                >
                  {t("Show {count} of low importance", { count: assets.length })}
                </Button>
              ) : (
                <ul className="divide-y border-y">
                  {assets.map((asset) => (
                    <li key={asset.object_id}>
                      <button
                        type="button"
                        onClick={() => setOpen(asset.object_id)}
                        className="flex w-full items-center gap-5 py-3.5 text-start transition-colors hover:bg-muted/50"
                      >
                        <ScoreBar score={asset.score} level={asset.level} />
                        <span className="min-w-0 flex-1">
                          <span className="flex items-center gap-1.5 font-medium text-sm">
                            {asset.name}
                            {asset.certified && (
                              <BadgeCheck className="size-3.5 text-signal" aria-label={t("Confirmed by a person")} />
                            )}
                          </span>
                          <span className="mt-0.5 block text-muted-foreground text-sm">{asset.why}</span>
                        </span>
                      </button>
                    </li>
                  ))}
                </ul>
              )}
            </section>
          );
        })
      )}
      <AssetSheet id={open} onClose={() => setOpen(null)} />
    </PageShell>
  );
}
