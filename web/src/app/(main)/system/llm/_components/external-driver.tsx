"use client";

import * as React from "react";

import Link from "next/link";

import { useQuery } from "@tanstack/react-query";
import { CopyIcon } from "lucide-react";
import { toast } from "sonner";

import { ReadErrorNotice } from "@/components/read-error-notice";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import { t } from "@/i18n";
import { api } from "@/lib/api";
import { copyText } from "@/lib/utils";

function waitingLabel(started: boolean, paused: boolean, claimed: boolean, frontier: number): string {
  if (paused) return t("Paused");
  if (claimed) return t("Claimed");
  if (started && frontier > 0) return t("Waiting for driver");
  if (started) return t("Idle");
  return t("Starting");
}

export function ExternalDriverPanel() {
  const overview = useQuery({
    queryKey: ["externalDriver"],
    queryFn: api.driverOverview,
    refetchInterval: 5000,
  });
  const tasks = overview.data?.tasks ?? [];
  const origin = typeof window === "undefined" ? "http://localhost:8787" : window.location.origin;
  const snippet = `ARTEX_URL=${origin}\nARTEX_TOKEN=<operator token>`;

  async function copySnippet() {
    const ok = await copyText(snippet);
    if (ok) toast.success(t("Copied"));
    else toast.error(t("Copy failed; select the text manually to copy"));
  }

  return (
    <div className="grid gap-4">
      <Card>
        <CardHeader>
          <CardTitle>{t("External driver")}</CardTitle>
          <CardDescription>
            {t(
              "An outside agent such as Cursor runs these tasks. ARTEX keeps the sandbox, scope, intercept rules, approvals, graphs and evidence.",
            )}
          </CardDescription>
        </CardHeader>
        <CardContent className="grid gap-3 text-sm">
          <p className="text-muted-foreground">
            {t(
              "External tasks wait for the outside agent to plan and claim intents. Connect an MCP client with ARTEX_URL and ARTEX_TOKEN, then plan, claim, call tools, and finish.",
            )}
          </p>
          <div className="grid gap-2 rounded-md border p-3">
            <div className="flex items-center justify-between gap-2">
              <span className="font-medium">{t("MCP connection")}</span>
              <Button size="sm" variant="outline" onClick={() => void copySnippet()}>
                <CopyIcon /> {t("Copy")}
              </Button>
            </div>
            <pre className="overflow-x-auto font-mono text-xs">{snippet}</pre>
            <p className="text-muted-foreground text-xs">
              {t(
                "Use the operator session token from this browser, or a token issued for the MCP client. Never paste the token into a chat.",
              )}
            </p>
          </div>
        </CardContent>
      </Card>

      <Card>
        <CardHeader>
          <CardTitle>{t("External tasks")}</CardTitle>
          <CardDescription>
            {t("A started task with open intents is waiting for a driver, even while the engine badge says Idle.")}
          </CardDescription>
        </CardHeader>
        <CardContent className="grid gap-3">
          {overview.isError && <ReadErrorNotice error={overview.error} onRetry={() => void overview.refetch()} />}
          {!overview.data && !overview.isError && <p className="text-muted-foreground text-sm">{t("Loading…")}</p>}
          {overview.data && tasks.length === 0 && (
            <p className="text-muted-foreground text-sm">
              {t("No external-driver tasks yet. Create a task and turn on External driver.")}
            </p>
          )}
          {tasks.map((task) => {
            const claimed = typeof task.claimed_intent_id === "number";
            return (
              <div key={task.id} className="flex flex-wrap items-center gap-2 rounded-md border px-3 py-2">
                <div className="min-w-0 flex-1">
                  <div className="truncate font-medium text-sm">{task.name || task.description}</div>
                  <div className="text-muted-foreground text-xs">
                    #{task.id} · {t("Open intents")}: {task.frontier}
                    {claimed ? ` · ${t("Claimed")} #${task.claimed_intent_id}` : ""}
                  </div>
                </div>
                <Badge variant="outline">{waitingLabel(task.started, task.paused, claimed, task.frontier)}</Badge>
                <Button size="sm" variant="outline" asChild>
                  <Link href={`/function/tasks/detail?id=${encodeURIComponent(task.id)}`}>{t("Open task")}</Link>
                </Button>
              </div>
            );
          })}
        </CardContent>
      </Card>
    </div>
  );
}
