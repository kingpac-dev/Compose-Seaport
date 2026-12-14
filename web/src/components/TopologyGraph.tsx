import { useEffect, useState } from 'react';
import { Background, Controls, ReactFlow, type Edge, type Node } from '@xyflow/react';
import ELK from 'elkjs/lib/elk.bundled.js';
import type { TopologyGraphData } from '../api/client';

const elk = new ELK();

interface TopologyGraphProps {
  graph: TopologyGraphData;
  height?: string;
}

export function TopologyGraph({ graph, height = '380px' }: TopologyGraphProps) {
  const [nodes, setNodes] = useState<Node[]>([]);
  const [edges, setEdges] = useState<Edge[]>([]);

  useEffect(() => {
    let cancelled = false;
    async function layout() {
      const elkGraph = {
        id: 'root',
        layoutOptions: {
          'elk.algorithm': 'layered',
          'elk.direction': 'RIGHT',
          'elk.spacing.nodeNode': '40',
          'elk.layered.spacing.nodeNodeBetweenLayers': '70',
        },
        children: graph.nodes.map((n) => ({
          id: n.id,
          width: 190,
          height: 58,
        })),
        edges: graph.edges.map((e) => ({
          id: e.id,
          sources: [e.source],
          targets: [e.target],
        })),
      };
      const layouted = await elk.layout(elkGraph);
      if (cancelled) return;

      const posMap = new Map<string, { x: number; y: number }>();
      for (const ch of layouted.children || []) {
        posMap.set(ch.id, { x: ch.x ?? 0, y: ch.y ?? 0 });
      }

      const rfNodes: Node[] = graph.nodes.map((n) => {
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
          position: posMap.get(n.id) || { x: 0, y: 0 },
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

      const rfEdges: Edge[] = graph.edges.map((e) => ({
        id: e.id,
        source: e.source,
        target: e.target,
        label: e.kind,
        animated: e.kind === 'network',
        style: { stroke: e.kind === 'volume' ? '#4ade80' : '#38bdf8' },
      }));

      setNodes(rfNodes);
      setEdges(rfEdges);
    }
    if (graph.nodes.length > 0) {
      void layout();
    } else {
      setNodes([]);
      setEdges([]);
    }
    return () => {
      cancelled = true;
    };
  }, [graph]);

  return (
    <div style={{ height }} className="w-full overflow-hidden rounded-lg border border-slate-800 bg-slate-950">
      <ReactFlow nodes={nodes} edges={edges} fitView>
        <Background color="#1e293b" gap={18} />
        <Controls />
      </ReactFlow>
    </div>
  );
}
