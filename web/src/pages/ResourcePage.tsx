import { useEffect, type ReactNode } from 'react';
import { Alert, Box, CircularProgress, Stack } from '@mui/material';
import { useParams, useSearchParams } from 'react-router-dom';

import { useFederationClusters } from '../api/federation';
import { useClusterSelection } from '../shell/ClusterSelectionContext';
import { useGraph, useResource } from '../api/graph';
import { getWatchClient } from '../api/watchClient';
import { ResourceDetailPanel } from '../components/ResourceDetailPanel';
import { ImpactExplorer } from '../components/ImpactExplorer';

// Outer Box owns the chrome inset so the content doesn't butt up
// against the LeftClusterStrip. Same convention as the other framed
// pages — TopologyPage skips it because the canvas is full-bleed.
function Framed({ children }: { children: ReactNode }) {
  return (
    <Box sx={{ padding: { xs: 'var(--atlas-space-4)', md: 'var(--atlas-space-8)' }, width: '100%', overflow: 'auto' }}>
      {children}
    </Box>
  );
}

// A member-qualified deep link is authoritative, including on reload and back.
// Never guess a member from the first matching namespace or name.
export function ResourcePage() {
  const params = useParams<{ namespace: string; kind: string; name: string }>();
  // Map the URL '_' sentinel back to "" so client-side display
  // matches the server's notion of cluster-scoped resources.
  const namespace = params.namespace === '_' ? '' : (params.namespace ?? '');
  const kind = params.kind ?? '';
  const name = params.name ?? '';

  const [query, setQuery] = useSearchParams();
  const { selected, setSelected } = useClusterSelection();
  const inventory = useFederationClusters();
  const available = inventory.data?.clusters ?? [];
  const federated = inventory.data?.mode === 'federated' || available.length > 0;
  const clusterId = query.get('cluster') ?? selected ?? '';
  const invalid = query.getAll('cluster').length > 1 || (query.has('cluster') && !clusterId);
  const resolved = inventory.isSuccess || inventory.error?.status === 404;
  const allowed = resolved && !invalid && (clusterId ? available.includes(clusterId) : !federated);
  useEffect(() => {
    if (!allowed || !clusterId) return;
    if (!query.has('cluster')) setQuery({ cluster: clusterId }, { replace: true });
    if (selected !== clusterId) setSelected(clusterId);
  }, [allowed, clusterId, query, selected, setQuery, setSelected]);

  const detail = useResource({ clusterId, namespace, kind: allowed ? kind : null, name });
  const view = useGraph({ level: 'resource', namespace, kind, name }, allowed && !clusterId);
  const id = (clusterId ? clusterId + ':' : '') + [namespace, kind, name].join('/');

  useEffect(() => {
    const client = getWatchClient();
    if (!allowed || clusterId || !client || !kind || !name) return;
    client.setFilter({ level: 'resource', namespace, kind, name });
    return () => {
      client.setFilter({ level: 'cluster' });
    };
  }, [allowed, clusterId, namespace, kind, name]);

  if (inventory.isLoading || detail.isLoading) {
    return (
      <Framed>
        <Stack alignItems="center" sx={{ py: 4 }}>
          <CircularProgress size={24} />
        </Stack>
      </Framed>
    );
  }
  if (!allowed) {
    return <Framed><Alert severity="warning">{!resolved ? inventory.error?.message :
      clusterId || invalid ? 'The requested cluster is unavailable.' : 'Select a cluster to view this resource.'}</Alert></Framed>;
  }
  if (detail.isError || !detail.data) {
    return (
      <Framed>
        <Alert severity="error">
          {(detail.error as Error)?.message ?? 'failed to load resource'}
        </Alert>
      </Framed>
    );
  }

  return (
    <Framed>
      <ImpactExplorer
        key={id + '/' + (detail.data.resource.uid || '')}
        target={{ id, clusterId, namespace, kind, name, expectedUID: detail.data.resource.uid }}
      />
      <ResourceDetailPanel
        resource={detail.data.resource}
        incoming={detail.data.incoming}
        outgoing={detail.data.outgoing}
        mermaidText={view.data?.mermaid}
      />
    </Framed>
  );
}
