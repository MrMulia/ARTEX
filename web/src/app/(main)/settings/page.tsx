"use client";

import Link from "next/link";

import { PageShell, SectionTitle } from "@/components/antigent/bits";
import { t } from "@/i18n";
import { settingsGroups } from "@/navigation/sidebar/sidebar-items";

export default function SettingsPage() {
  return (
    <PageShell title={t("Settings")} lead={t("Models, agents, connections and everything else.")}>
      <div className="grid gap-x-12 gap-y-8 sm:grid-cols-2">
        {settingsGroups.map((group) => (
          <section key={group.id}>
            <SectionTitle>{group.label}</SectionTitle>
            <ul className="divide-y border-y">
              {group.items.map((item) =>
                "url" in item ? (
                  <li key={item.id}>
                    <Link
                      prefetch={false}
                      href={item.url}
                      className="flex items-center gap-3 py-2.5 text-sm transition-colors hover:bg-muted/50"
                    >
                      {item.icon && <item.icon className="size-4 text-muted-foreground" aria-hidden />}
                      {item.title}
                    </Link>
                  </li>
                ) : null,
              )}
            </ul>
          </section>
        ))}
      </div>
    </PageShell>
  );
}
