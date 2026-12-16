import { useEffect, useRef } from 'react';
import '@xyflow/react/dist/style.css';
import {
  Background,
  Controls,
  MiniMap,
  ReactFlow,
  useEdgesState,
  useNodesState,
  type Edge,
  type Node,
  type ReactFlowInstance,
} from '@xyflow/react';
import ELK from 'elkjs/lib/elk.bundled.js';
import type { TopologyGraphData } from '../api/client';

const elk = new ELK();

interface TopologyGraphProps {
  graph?: TopologyGraphData | null;
  height?: string;
}

export function TopologyGraph({ graph, height = '380px' }: TopologyGraphProps) {
  const [nodes, setNodes, onNodesChange] = useNodesState<Node>([]);
  const [edges, setEdges, onEdgesChange] = useEdgesState<Edge>([]);
  const rfRef = useRef<ReactFlowInstance | null>(null);

  useEffect(() => {
    let cancelled = false;
    let rafId = 0;
    const rawNodes = graph?.nodes ?? [];
    const nodeIds = new Set(rawNodes.map((n) => n.id));
    const rawEdges = (graph?.edges ?? []).filter((e) => nodeIds.has(e.source) && nodeIds.has(e.target));

    async function layout() {
      const posMap = new Map<string, { x: number; y: number }>();
      try {
        const elkGraph = {
          id: 'root',
          layoutOptions: {
            'elk.algorithm': 'layered',
            'elk.direction': 'RIGHT',
            'elk.spacing.nodeNode': '40',
            'elk.layered.spacing.nodeNodeBetweenLayers': '70',
          },
          children: rawNodes.map((n) => ({
            id: n.id,
            width: 190,
            height: 58,
          })),
          edges: rawEdges.map((e) => ({
            id: e.id,
            sources: [e.source],
            targets: [e.target],
          })),
        };
        const layouted = await elk.layout(elkGraph);
        for (const ch of layouted.children || []) {
          posMap.set(ch.id, { x: ch.x ?? 0, y: ch.y ?? 0 });
        }
      } catch {
        rawNodes.forEach((n, idx) => {
          posMap.set(n.id, { x: (idx % 3) * 230, y: Math.floor(idx / 3) * 105 });
        });
      }
      if (cancelled) return;

      const rfNodes: Node[] = rawNodes.map((n, idx) => {
        const bg =
          n.kind === 'service'
            ? '#083344'
            : n.kind === 'network'
            ? n.internal
              ? '#1e1b4b'
              : '#172554'
            : '#14532d';
        const border =
          n.kind === 'service' ? '#22d3ee' : n.kind === 'network' ? '#818cf8' : '#4ade80';
        const sub =
          n.kind === 'network'
            ? n.internal
              ? 'network (internal: true)'
              : 'network'
            : n.meta?.image || n.kind;

        return {
          id: n.id,
          position: posMap.get(n.id) || { x: (idx % 3) * 230, y: Math.floor(idx / 3) * 105 },
          data: { label: `${n.label}\n[${sub}]` },
          style: {
            background: bg,
            color: '#f8fafc',
            border: `1px solid ${border}`,
            borderRadius: '10px',
            padding: '8px 12px',
            fontSize: '12px',
            whiteSpace: 'pre-line',
            width: 190,
          },
        };
      });

      const rfEdges: Edge[] = rawEdges.map((e) => ({
        id: e.id,
        source: e.source,
        target: e.target,
        label: e.kind,
        animated: e.kind === 'network',
        style: { stroke: e.kind === 'volume' ? '#4ade80' : '#38bdf8' },
      }));

      setNodes(rfNodes);
      setEdges(rfEdges);
      rafId = requestAnimationFrame(() => {
        rfRef.current?.fitView({ padding: 0.18 });
      });
    }

    if (rawNodes.length > 0) {
      void layout();
    } else {
      setNodes([]);
      setEdges([]);
    }
    return () => {
      cancelled = true;
      if (rafId) cancelAnimationFrame(rafId);
    };
  }, [graph, setNodes, setEdges]);

  return (
    <div className="space-y-2">
      <div className="flex flex-wrap items-center gap-4 text-[11px] text-slate-400">
        <span className="flex items-center gap-1.5">
          <span className="h-2.5 w-2.5 rounded-sm border border-[#22d3ee] bg-[#083344]" />
          Service
        </span>
        <span className="flex items-center gap-1.5">
          <span className="h-2.5 w-2.5 rounded-sm border border-[#818cf8] bg-[#172554]" />
          Network
        </span>
        <span className="flex items-center gap-1.5">
          <span className="h-2.5 w-2.5 rounded-sm border border-[#4ade80] bg-[#14532d]" />
          Volume
        </span>
      </div>
      <div style={{ height }} className="w-full overflow-hidden rounded-lg border border-slate-800 bg-slate-950">
        <ReactFlow
          nodes={nodes}
          edges={edges}
          onNodesChange={onNodesChange}
          onEdgesChange={onEdgesChange}
          onInit={(inst) => {
            rfRef.current = inst;
          }}
          fitView
        >
          <Background color="#1e293b" gap={18} />
          <Controls className="!rounded-lg !border !border-slate-700 !bg-slate-900/95 !shadow-lg [&>button]:!border-slate-800 [&>button]:!bg-slate-900 [&>button]:!fill-slate-300 [&>button:hover]:!bg-slate-800" />
          <MiniMap
            pannable
            zoomable
            className="!rounded-lg !border !border-slate-700 !bg-slate-900/90"
            maskColor="rgba(2, 6, 23, 0.75)"
            nodeColor="#0ea5e9"
          />
        </ReactFlow>
      </div>
    </div>
  );
}

export default TopologyGraph;
