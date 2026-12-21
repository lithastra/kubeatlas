import { useMemo } from 'react';
import { Alert, Box, CircularProgress, Stack, Typography } from '@mui/material';
import { DataGrid, type GridColDef, type GridRowParams } from '@mui/x-data-grid';
import { useTranslation } from 'react-i18next';
import { useNavigate } from 'react-router-dom';

import { useFederationGraph } from '../api/federation';
import { useNamespaceGraph } from '../api/graph';
import { useAppSelector } from '../store';

// ResourceTable renders the namespace-level aggregation as a sortable
// DataGrid: one row per node (workloads as aggregated, configs / SAs
// / PVCs as raw resources). Row click navigates to the resource
// detail page.
export function ResourceTable({ members }: { members?: string[] }) {
  const { t } = useTranslation('translation');
  const navigate = useNavigate();
  const namespace = useAppSelector((s) => s.filter.namespace);
  const local = useNamespaceGraph(members ? null : namespace);
  const federation = useFederationGraph({ clusters: namespace && members ? members : [] });
  const { data, isLoading, isError, error } = members ? federation : local;

  const rows = useMemo(() => {
    if (!data) return [];
    return data.nodes.filter((n) => !members || (n.namespace === namespace && n.clusterId && members.includes(n.clusterId))).map((n) => ({
      clusterId: n.clusterId,
      id: n.id,
      kind: n.kind ?? '',
      namespace: n.namespace ?? '',
      name: n.name ?? n.label ?? n.id,
      // Phase 1 v0.1.0 doesn't surface K8s status; leave the column
      // blank so adding it later is just data wiring.
      status: 'N/A',
      // Phase 1 v0.1.0 doesn't compute Age client-side. Real
      // creationTimestamp parsing lands once the resource detail
      // endpoint surfaces it (it already does via Resource.Raw).
      age: '—',
    }));
  }, [data, members, namespace]);

  // Columns declare only minWidths; DataGrid's autosizeOnMount
  // measures cell content and resizes each column to fit, so a
  // CRD with a long PascalCase kind name doesn't ellipse.
  const columns: GridColDef[] = useMemo(
    () => [
      ...(members ? [{ field: 'clusterId', headerName: 'Cluster', minWidth: 120 }] : []),
      { field: 'kind', headerName: t('list.column.kind'), minWidth: 140 },
      { field: 'name', headerName: t('list.column.name'), flex: 1, minWidth: 200 },
      { field: 'namespace', headerName: t('list.column.namespace'), minWidth: 120 },
      { field: 'age', headerName: t('list.column.age'), minWidth: 80 },
      { field: 'status', headerName: t('list.column.status'), minWidth: 100 },
    ],
    [t, members]
  );

  if (!namespace) {
    return (
      <Alert severity="info">{t('filter.namespace.all')}</Alert>
    );
  }
  if (isLoading) {
    return (
      <Stack spacing={1} alignItems="center" sx={{ py: 4 }}>
        <CircularProgress size={24} />
        <Typography variant="body2" color="text.secondary">
          {t('list.loading')}
        </Typography>
      </Stack>
    );
  }
  if (isError) {
    return <Alert severity="error">{(error as Error)?.message ?? 'unknown error'}</Alert>;
  }
  if (rows.length === 0) {
    return <Alert severity="info">{t('list.empty')}</Alert>;
  }
  return (
    <Box sx={{ width: '100%' }}>
      <DataGrid
        autoHeight
        rows={rows}
        columns={columns}
        autosizeOnMount
        autosizeOptions={{
          includeHeaders: true,
          includeOutliers: true,
          // Cap so a single absurdly long resource name doesn't
          // stretch the column past readable width — the cell
          // still ellipses beyond this and the full value shows
          // in the row's hover tooltip / detail page.
          outliersFactor: 1.5,
          expand: true,
        }}
        initialState={{
          pagination: { paginationModel: { pageSize: 25, page: 0 } },
        }}
        pageSizeOptions={[25, 50, 100]}
        onRowClick={(params: GridRowParams) => {
          const row = params.row as { clusterId?: string; kind: string; namespace: string; name: string };
          const path = [row.namespace || '_', row.kind, row.name].map(encodeURIComponent).join('/');
          const query = row.clusterId ? '?' + new URLSearchParams({ cluster: row.clusterId }) : '';
          navigate('/resources/' + path + query);
        }}
        sx={{ cursor: 'pointer' }}
      />
    </Box>
  );
}
