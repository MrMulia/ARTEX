import { t } from "@/i18n";
import { ApiError, apiFetch, errorMessage } from "@/lib/api-fetch";

// The defensive side: ontology, mirror and fish tank (server/antigent_*.go).

export type Level = "critical" | "high" | "medium" | "low";

export interface Reason {
  factor: "data" | "service" | "exposure";
  points: number;
  text: string;
}

export interface CriticalAsset {
  object_id: number;
  key: string;
  name: string;
  score: number;
  level: Level;
  why: string;
  reasons: Reason[] | null;
  data: string[];
  services: string[];
  certified: boolean;
  unknown: string[];
}

export interface CriticalResponse {
  total: number;
  assets: CriticalAsset[];
  reaches: [number, number][];
  exposure: Record<string, string>;
}

export interface OntologyLink {
  link: string;
  direction: "in" | "out";
  id: number;
  type: string;
  key: string;
  name: string;
}

export interface ObjectDetail {
  object: {
    id: number;
    type: string;
    key: string;
    name: string;
    attrs: Record<string, unknown>;
    source: string;
    confidence: number;
    certified: boolean;
    certified_by?: string;
    last_seen: string;
    links: OntologyLink[];
  };
  events: { id: number; action: string; actor: string; created_at: string }[];
  criticality: CriticalAsset | null;
}

export interface Proposal {
  id: number;
  reason: string;
  proposed_by: string;
  created_at: string;
  content: {
    objects: { type: string; key: string; name: string }[] | null;
    links: { type: string; from: string; to: string }[] | null;
  };
}

export interface MirrorStep {
  kind: string;
  from_id: number;
  to_id: number;
  to: string;
  to_type: string;
  technique: { id: string; name: string };
  how: string;
  evidence: string;
  breaks: string;
  slowed_by: string[];
  effort: number;
}

export interface MirrorPath {
  rank: number;
  entry: string;
  target: string;
  target_why: string;
  steps: MirrorStep[];
  reaches: { id: number; name: string; step: number }[];
  also_from: string[];
  effort: number;
  score: number;
  break: { step: number; control: string; paths_cut: number };
}

export interface MirrorBait {
  kind: "credential" | "service";
  place: string;
  resembles: string;
  paths: number;
  why: string;
}

export interface MirrorVerdict {
  rank: number;
  plausible: boolean;
  likely_next: string;
  evidence: string[];
  breaking_control: string;
  note: string;
}

export interface MirrorResponse {
  paths: MirrorPath[];
  bait: MirrorBait[];
  run: {
    review: { summary: string; verdicts: MirrorVerdict[] } | null;
    reviewer: string;
    tokens: number;
    reviewed_at: string | null;
  } | null;
  stale: boolean;
}

export interface TankCatch {
  id: string;
  bite: "decoy" | "planted_login";
  bite_path: string;
  client: string;
  user_agent: string;
  diverted: boolean;
  first_seen: string;
  last_seen: string;
  requests: number;
  pages: number;
  held_ms: number;
  tokens_served: number;
  tokens_reread: number;
  trail: { at: string; kind: string; path: string }[];
  suspicion: string[];
  lesson: { path_rank: number; target: string; matched: string[]; missed: string[]; surprise: string[] };
}

export interface TankResponse {
  configured: boolean;
  state: { mode: "monitor" | "enforce"; decoys: number; reported_at: string } | null;
  catches: TankCatch[];
  bait: MirrorBait[];
  totals: { catches: number; diverted: number; held_ms: number; tokens_served: number; tokens_reread: number };
}

export interface HomeResponse {
  empty: boolean;
  proposals: number;
  uncertified: number;
  unknown_exposure: number;
  catches_today: number;
  critical: CriticalAsset[];
  best_fix: MirrorPath | null;
  paths: number;
  changes: { action: string; actor: string; source: string; name: string; count: number; at: string }[];
  cost: { days: number; tokens: number; decisions: number };
}

async function call<T>(path: string, init?: RequestInit): Promise<T> {
  const res = await apiFetch(path, init);
  if (!res.ok) throw new ApiError(await errorMessage(res, `${t("Failed to load")} (HTTP ${res.status})`), res.status);
  return (await res.json()) as T;
}

const send = <T>(path: string, body: unknown) =>
  call<T>(path, { method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify(body) });

export const antigent = {
  home: () => call<HomeResponse>("/home"),
  critical: () => call<CriticalResponse>("/ontology/critical?limit=200"),
  object: (id: number) => call<ObjectDetail>(`/ontology/objects/${id}`),
  certify: (id: number, certified: boolean) => send(`/ontology/objects/${id}/certify`, { certified }),
  loadDemo: () => send("/ontology/import?demo=1", {}),
  syncInventory: () => send("/ontology/sync", {}),
  importFile: (file: File) => {
    const csv = file.name.toLowerCase().endsWith(".csv");
    const query = csv ? `?format=csv&source=${encodeURIComponent(file.name)}` : "";
    return call(`/ontology/import${query}`, { method: "POST", body: file });
  },
  proposals: () => call<{ proposals: Proposal[] }>("/ontology/proposals").then((r) => r.proposals),
  decide: (id: number, accept: boolean) => send(`/ontology/proposals/${id}`, { accept }),
  mirror: () => call<MirrorResponse>("/mirror"),
  review: () => send("/mirror/review", {}),
  tank: () => call<TankResponse>("/tank"),
  tankPlan: () => call<unknown>("/tank/plan"),
};
