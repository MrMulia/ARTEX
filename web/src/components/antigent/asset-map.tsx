"use client";

import * as React from "react";

import {
  Background,
  type Edge,
  Handle,
  MarkerType,
  type Node,
  type NodeProps,
  Position,
  ReactFlow,
  ReactFlowProvider,
} from "@xyflow/react";
import "@xyflow/react/dist/style.css";

import { t } from "@/i18n";
import type { CriticalAsset, CriticalResponse } from "@/lib/antigent";
import { cn } from "@/lib/utils";

const COLUMN = 250;
const ROW = 74;
const outside = new Set(["internet", "partner", "vpn"]);

type AssetNode = Node<{ asset: CriticalAsset }, "asset">;
type HeadNode = Node<{ label: string }, "head">;

function AssetCard({ data, selected }: NodeProps<AssetNode>) {
  const { asset } = data;
  const strong = asset.level === "critical" || asset.level === "high";
  return (
    <div
      className={cn(
        "w-48 cursor-pointer rounded-lg border bg-card px-3 py-2 text-start transition-colors hover:border-foreground/40",
        asset.level === "critical" && "border-signal",
        selected && "border-foreground/60",
      )}
    >
      <Handle type="target" position={Position.Left} className="opacity-0!" />
      <div className={cn("truncate text-xs", strong ? "font-medium" : "text-muted-foreground")}>{asset.name}</div>
      <div className="text-[11px] text-muted-foreground tabular-nums">{Math.round(asset.score)}</div>
      <Handle type="source" position={Position.Right} className="opacity-0!" />
    </div>
  );
}

function ColumnHead({ data }: NodeProps<HeadNode>) {
  return <div className="w-48 text-muted-foreground text-xs">{data.label}</div>;
}

const nodeTypes = { asset: AssetCard, head: ColumnHead };

// The columns read from left to right the way an attacker has to travel: what can be
// contacted from outside, then one network step further each.
function layout(data: CriticalResponse): { nodes: (AssetNode | HeadNode)[]; edges: Edge[] } {
  const depth = new Map<number, number>();
  let frontier = data.assets.filter((a) => outside.has(data.exposure[a.object_id])).map((a) => a.object_id);
  for (const id of frontier) depth.set(id, 0);
  for (let step = 1; frontier.length > 0; step++) {
    const next: number[] = [];
    for (const [from, to] of data.reaches) {
      if (frontier.includes(from) && !depth.has(to)) {
        depth.set(to, Math.min(step, 3));
        next.push(to);
      }
    }
    frontier = next;
  }
  const columns: CriticalAsset[][] = [[], [], [], [], []];
  for (const asset of data.assets) columns[depth.get(asset.object_id) ?? 4].push(asset);
  const labels = [t("Open to outside"), t("One step in"), t("Two steps in"), t("Deeper"), t("No known way in")];
  const nodes: (AssetNode | HeadNode)[] = [];
  let x = 0;
  columns.forEach((assets, column) => {
    if (assets.length === 0) return;
    const shared = { draggable: false, connectable: false };
    nodes.push({
      id: `head-${column}`,
      type: "head",
      position: { x, y: -34 },
      data: { label: labels[column] },
      selectable: false,
      ...shared,
    });
    assets.forEach((asset, row) => {
      nodes.push({
        id: String(asset.object_id),
        type: "asset",
        position: { x, y: row * ROW },
        data: { asset },
        ...shared,
      });
    });
    x += COLUMN;
  });
  const edges = data.reaches.map(([from, to]) => ({
    // An inward edge leads from the outside one step closer to its end.
    data: { inward: (depth.get(from) ?? 9) < (depth.get(to) ?? 0) },
    id: `${from}-${to}`,
    source: String(from),
    target: String(to),
    style: { stroke: "var(--border)" },
    markerEnd: { type: MarkerType.ArrowClosed, color: "var(--muted-foreground)", width: 14, height: 14 },
  }));
  return { nodes, edges };
}

export function AssetMap({ data, onOpen }: { readonly data: CriticalResponse; readonly onOpen: (id: number) => void }) {
  const { nodes, edges } = React.useMemo(() => layout(data), [data]);
  const [focus, setFocus] = React.useState<string | null>(null);
  const important = React.useMemo(
    () =>
      new Set(data.assets.filter((a) => a.level === "critical" || a.level === "high").map((a) => String(a.object_id))),
    [data],
  );
  // At rest only the ways in to important machines show; hovering one shows all of its own.
  const shown = edges.map((edge) => {
    const own = focus !== null && (edge.source === focus || edge.target === focus);
    return {
      ...edge,
      hidden: focus ? !own : !(edge.data?.inward && important.has(edge.target)),
      style: { stroke: own ? "var(--signal)" : "var(--muted-foreground)", opacity: own ? 1 : 0.35 },
    };
  });
  return (
    <ReactFlowProvider>
      <div className="h-[65vh] overflow-hidden rounded-xl border">
        <ReactFlow
          nodes={nodes}
          edges={shown}
          nodeTypes={nodeTypes}
          fitView
          fitViewOptions={{ padding: "32px" }}
          minZoom={0.3}
          onNodeClick={(_, node) => node.type === "asset" && onOpen(Number(node.id))}
          onNodeMouseEnter={(_, node) => setFocus(node.id)}
          onNodeMouseLeave={() => setFocus(null)}
          proOptions={{ hideAttribution: true }}
        >
          <Background gap={24} size={1} className="opacity-50" />
        </ReactFlow>
      </div>
    </ReactFlowProvider>
  );
}
