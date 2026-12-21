import { useEffect, useMemo, useRef, useState } from 'react';
import { Alert, Box, Button, CircularProgress, FormControlLabel, Switch, Tooltip } from '@mui/material';
import { useTranslation } from 'react-i18next';

import { useFederationClusters, useFederationGraph } from '../api/federation';
import { useGraph } from '../api/graph';
import { useOtelOverlay } from '../api/otel';
import { parseImpactTarget, useImpact } from '../api/impact';
import { mergeOverlayEdges } from '../lib/overlay';
import type { Level } from '../api/types';
import { LabelFilter } from '../components/LabelFilter';
import { LevelTabs } from '../components/LevelTabs';
import { NamespacePicker } from '../components/NamespacePicker';
import { BlastRadiusPanel } from '../components/BlastRadiusPanel';
import { DiffChangeLog } from '../components/DiffChangeLog';
import {
  EdgeTypeFilter,
  EDGE_PRESET_TYPES,
  type EdgeFilterPreset,
} from '../components/EdgeTypeFilter';
import { NodeDetailPanel } from '../components/NodeDetailPanel';
import { TopologyView, type TopologyControls } from '../components/TopologyView';
import { Panel } from '../design';
import { CompassWidget, useBlastRadius, useClusterSelection, useDiffMode, useRightPanel, ZoomScaleWidget } from '../shell';
import { useAppSelector } from '../store';

// TopologyPage is the cartography graph view. The canvas fills the
// shell's centre region; selection feeds the shell's right context
// panel (via useRightPanel) so the design's one-graph-many-modes
// pattern works without a separate detail route.
export function TopologyPage() {
  const { t } = useTranslation('translation');
  const [level, setLevel] = useState<Level>('cluster');
  const [labelFilter, setLabelFilter] = useState<Record<string, string>>({});
  const namespace = useAppSelector((s) => s.filter.namespace);
  const { setContent } = useRightPanel();
  const blast = useBlastRadius();
  const diff = useDiffMode();
  const cluster = useClusterSelection();
  const inventory = useFederationClusters();
  const available = inventory.data?.clusters ?? [];
  const federated = Boolean(cluster.selected) || inventory.data?.mode === 'federated' || available.length > 0;
  const members = cluster.selected ? [cluster.selected] : available;
  const inScope = (id: string) => federated ? members.includes(id) : id === '';
  const [zoom, setZoom] = useState(1);
  const [edgePreset, setEdgePreset] = useState<EdgeFilterPreset>('all');
  const [overlayOn, setOverlayOn] = useState(false);
  const [filtersOpen, setFiltersOpen] = useState(false);
  const controlsRef = useRef<TopologyControls | null>(null);
  const [selectedNodeID, setSelectedNodeID] = useState<string | null>(null);
  // Closing the shell panel clears its content, not the graph selection.
  // A second tap/Enter on that same node must still reopen the detail.
  const [selectionRevision, setSelectionRevision] = useState(0);
  const target = useMemo(() => blast.active && blast.rootId ? parseImpactTarget(blast.rootId, blast.expectedUID) : null, [blast.active, blast.rootId, blast.expectedUID]);
  const scopedTarget = target && inScope(target.clusterId) && !diff.active ? target : null;
  const impact = useImpact(scopedTarget, blast.direction, blast.depth);
  const { isFetching: impactLoading, error: impactError, refetch: refreshImpact } = impact;
  const impactResponse = scopedTarget && !impact.isFetching && !impact.isError ? impact.data : undefined;
  const { exit: exitImpact } = blast;
  useEffect(() => () => exitImpact(), [exitImpact]);
  useEffect(() => { exitImpact(); setSelectedNodeID(null); setContent(null); }, [cluster.selected, exitImpact, setContent]);

  // Share the complete member inventory with the picker. Older federation
  // servers ignore namespace parameters, so scope the canvas locally.
  const fedQuery = useFederationGraph({ clusters: members, level: 'resource' });
  const params =
    level === 'cluster'
      ? { level: 'cluster' as const, labels: labelFilter }
      : { level: 'namespace' as const, namespace: namespace ?? undefined, labels: labelFilter };
  const legacy = inventory.error?.status === 404;
  const localQuery = useGraph(params, !federated && (inventory.isSuccess || legacy));
  const query = federated ? fedQuery : localQuery;
  const isLoading = inventory.isLoading || query.isLoading;
  const error = legacy ? query.error : inventory.error ?? query.error;
  const isError = Boolean(error);
  const data = useMemo(() => {
    const view = query.data;
    if (!view || !federated || level !== 'namespace' || !namespace) return view;
    const nodes = view.nodes.filter((node) => node.namespace === namespace);
    const visible = new Set(nodes.map((node) => node.id));
    const edges = view.edges.filter((edge) => visible.has(edge.from) && visible.has(edge.to));
    return { ...view, nodes, edges };
  }, [query.data, federated, level, namespace]);

  // F-204 OTel overlay. Namespace-scoped and single-cluster only — the
  // correlator infers workload→workload runtime edges within a
  // namespace, which only line up with nodes at the namespace level.
  // The observed CALLS_AT_RUNTIME edges are layered onto the
  // declarative view for rendering (mergeOverlayEdges is non-
  // destructive; invariant 2.2 keeps them out of the graph proper).
  const overlayActive = overlayOn && level === 'namespace' && Boolean(namespace) && !federated;
  const overlayQuery = useOtelOverlay(namespace ?? '', overlayActive);
  const viewData = useMemo(() => {
    if (!data) return data;
    if (overlayActive && overlayQuery.data) return mergeOverlayEdges(data, overlayQuery.data.edges);
    return data;
  }, [data, overlayActive, overlayQuery.data]);

  // Clear the right panel when leaving the topology page.
  useEffect(() => () => setContent(null), [setContent]);

  // While blast-radius mode is active, the right panel shows the
  // server summary instead of the single-node detail. Restore the last
  // selected node on exit; cluster switches must clear both surfaces.
  useEffect(() => {
    if (diff.active && diff.anchor) {
      setContent(<DiffChangeLog anchor={diff.anchor} namespace={namespace ?? ''} />);
      return;
    }
    if (blast.active && blast.rootId) {
      if (!scopedTarget) {
        setContent(null);
        return;
      }
      setContent(
        <BlastRadiusPanel
          response={impactResponse}
          loading={impactLoading}
          error={impactError}
          onRefresh={() => { if (scopedTarget) void refreshImpact(); }}
        />,
      );
    } else if (selectedNodeID && data?.nodes.some((node) => node.id === selectedNodeID)) {
      setContent(<NodeDetailPanel nodeId={selectedNodeID} concrete={data?.nodes.find((n) => n.id === selectedNodeID)?.type === 'resource'} />);
    } else {
      setContent(null);
    }
  }, [
    blast.active,
    blast.rootId,
    blast.depth,
    blast.direction,
    impactResponse,
    impactLoading,
    impactError,
    refreshImpact,
    scopedTarget,
    selectedNodeID,
    selectionRevision,
    cluster.selected,
    diff.active,
    diff.anchor,
    namespace,
    data,
    setContent,
  ]);

  const handleSelect = (id: string | null) => {
    blast.exit();
    setSelectedNodeID(id);
    setSelectionRevision((revision) => revision + 1);
  };

  return (
    <Box
      sx={{
        position: 'absolute',
        inset: 0,
        display: 'flex',
        flexDirection: 'column',
      }}
    >
      {/* Floating filter strip — sits over the canvas top-left so it
          doesn't carve space out of the graph viewport. */}
      <Panel
        variant="card"
        padding={2}
        sx={{
          position: 'absolute',
          top: 'var(--atlas-space-3)',
          left: 'var(--atlas-space-3)',
          zIndex: 5,
          width: 'calc(100% - 2 * var(--atlas-space-3))',
          maxWidth: 480,
          maxHeight: 'calc(100% - 2 * var(--atlas-space-3))',
          overflow: 'auto',
        }}
      >
        <Button onClick={() => setFiltersOpen((open) => !open)} aria-expanded={filtersOpen}
          aria-controls="topology-filters" sx={{ display: { xs: 'inline-flex', md: 'none' } }}>
          {filtersOpen ? 'Hide graph filters' : 'Show graph filters'}
        </Button>
        <Box id="topology-filters" sx={{ display: { xs: filtersOpen ? 'flex' : 'none', md: 'flex' }, gap: 2, alignItems: 'center', flexWrap: 'wrap', minWidth: 0 }}>
          <LevelTabs value={level} onChange={setLevel} disableWorkload disableResource />
          {level === 'namespace' && (inventory.isSuccess || legacy) && <NamespacePicker members={federated ? members : undefined} />}
          {!federated && <LabelFilter value={labelFilter} onChange={setLabelFilter} />}
          <EdgeTypeFilter value={edgePreset} onChange={setEdgePreset} />
          {!federated && level === 'namespace' && namespace && (
            <Tooltip title={t('otel.overlay.hint')}>
              <FormControlLabel
                sx={{ ml: 0 }}
                control={
                  <Switch
                    size="small"
                    checked={overlayOn}
                    onChange={(e) => setOverlayOn(e.target.checked)}
                    inputProps={{ 'aria-label': t('otel.overlay.toggle') }}
                  />
                }
                label={t('otel.overlay.toggle')}
              />
            </Tooltip>
          )}
        </Box>
      </Panel>

      {!isLoading && !isError && federated && !members.length ? (
        <CenteredOverlay><Alert severity="info">No clusters available</Alert></CenteredOverlay>
      ) : !isError && level === 'namespace' && !namespace ? (
        <CenteredOverlay>
          <Alert severity="info">{t('filter.namespace.all')}</Alert>
        </CenteredOverlay>
      ) : isLoading ? (
        <CenteredOverlay>
          <CircularProgress size={28} />
        </CenteredOverlay>
      ) : isError ? (
        <CenteredOverlay>
          <Alert severity="error">{(error as Error)?.message ?? 'unknown error'}</Alert>
        </CenteredOverlay>
      ) : (
        <>
          <TopologyView
            impactResponse={impactResponse}
            view={viewData}
            onSelect={handleSelect}
            onZoom={setZoom}
            onReady={(c) => {
              controlsRef.current = c;
              setZoom(c.currentZoom());
            }}
            visibleEdgeTypes={EDGE_PRESET_TYPES[edgePreset]}
          />
          <ZoomScaleWidget
            zoom={zoom}
            nodeCount={data?.nodes.length}
            onPickLevel={(targetZoom) => controlsRef.current?.zoomTo(targetZoom)}
          />
          <CompassWidget />
        </>
      )}
    </Box>
  );
}

function CenteredOverlay({ children }: { children: React.ReactNode }) {
  return (
    <Box
      sx={{
        flexGrow: 1,
        display: 'flex',
        alignItems: 'center',
        justifyContent: 'center',
      }}
    >
      {children}
    </Box>
  );
}
