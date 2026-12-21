/* ============================================================
 * federation — hooks for the /api/v1/federation/* endpoints.
 *
 * `useFederationClusters` lists the cluster IDs known to the
 * federation manager. On non-federated installs the endpoint
 * returns `{ clusters: [] }` (200 OK) — the UI treats that as
 * single-cluster mode and renders the strip with one "local" item.
 * ============================================================ */
import { useQuery, type QueryClient, type UseQueryResult } from '@tanstack/react-query';

import { ApiError, fetchJSON } from './client';
import type { Edge, ResourceDetailResponse, View, ViewEdge, ViewNode } from './types';

export interface FederationClustersResponse {
  mode?: 'single' | 'federated';
  resourceDetails?: boolean;
  clusters: string[];
}

// FederationNode mirrors pkg/aggregator.FederatedNode. Fields not
// relevant to a node's Type are absent.
interface FederationNode {
  id: string;
  type: 'resource' | 'cluster';
  clusterId: string;
  kind?: string;
  namespace?: string;
  name?: string;
  label?: string;
  resourceCount?: number;
  namespaceCount?: number;
  kindSummary?: Record<string, number>;
}

interface FederationView {
  level: string;
  clusters: string[];
  nodes: FederationNode[];
  edges: ViewEdge[];
}

const apiBase = '/api/v1';

export function useFederationClusters(): UseQueryResult<FederationClustersResponse, ApiError> {
  return useQuery<FederationClustersResponse, ApiError>({
    queryKey: ['federation-clusters'],
    queryFn: ({ signal }) =>
      fetchJSON<FederationClustersResponse>(`${apiBase}/federation/clusters`, { signal }),
    refetchInterval: 30_000,
    retry: (count, err) => {
      // 404 means the route isn't wired (older server) — don't retry.
      if (err instanceof ApiError && err.status === 404) return false;
      return count < 2;
    },
  });
}

export type FederationLevel = 'resource' | 'cluster';

export interface FederationGraphParams {
  clusters: string[];
  level?: FederationLevel;
}

// useFederationGraph wraps GET /api/v1/federation/graph?cluster=…
// Returns the response adapted to the same View shape the topology
// canvas already consumes (FederationNode → ViewNode with clusterId
// preserved on the node data), so TopologyView doesn't need a second
// code path for federated vs single-cluster fetches.
//
// 503 short-circuits the retry (federation is genuinely off — the
// caller should fall back to the regular /api/v1alpha1/graph hook).
// 400 also short-circuits because it usually means a stale cluster
// name in the picker that won't fix itself by retrying.
export function useFederationGraph(p: FederationGraphParams): UseQueryResult<View, ApiError> {
  const clusters = [...p.clusters].sort();
  const level: FederationLevel = p.level ?? 'resource';
  const enabled = clusters.length > 0;
  return useQuery<View, ApiError>({
    queryKey: ['federation-graph', clusters, level],
    enabled,
    queryFn: ({ signal }) => fetchFederationGraph(clusters, level, signal),
    retry: (count, err) => {
      if (!(err instanceof ApiError)) return count < 2;
      if (err.status === 503 || err.status === 400) return false;
      return count < 2;
    },
  });
}

async function fetchFederationGraph(clusters: string[], level: FederationLevel, signal: AbortSignal) {
  const qs = new URLSearchParams();
  qs.set('cluster', clusters.join(','));
  qs.set('level', level);
  const raw = await fetchJSON<FederationView>(
    `${apiBase}/federation/graph?${qs.toString()}`,
    { signal },
  );
  return federationViewToView(raw);
}

// federationViewToView projects the federation response onto the
// View shape the cytoscape adapter already speaks. The clusterId on
// each node is preserved as a data attribute so the stylesheet's
// `node[clusterId = "..."]` rule can pick it up.
function federationViewToView(raw: FederationView): View {
  const nodes: ViewNode[] = (raw.nodes ?? []).map((n) => {
    if (n.type === 'cluster') {
      return {
        id: n.id,
        type: 'aggregated',
        level: 'cluster',
        label: n.label ?? n.clusterId,
        kind: 'Cluster',
        name: n.clusterId,
        children_count: n.resourceCount ?? 0,
        children_summary: n.kindSummary,
        edge_count_in: 0,
        edge_count_out: 0,
        clusterId: n.clusterId,
      };
    }
    return {
      id: n.id,
      type: 'resource',
      kind: n.kind,
      namespace: n.namespace,
      name: n.name,
      label: n.kind && n.name ? `${n.kind}/${n.name}` : (n.name ?? n.id),
      edge_count_in: 0,
      edge_count_out: 0,
      clusterId: n.clusterId,
    };
  });
  return {
    level: raw.level === 'cluster' ? 'cluster' : 'resource',
    nodes,
    edges: raw.edges ?? [],
  };
}

export async function fetchMemberResource(
  client: QueryClient, clusterId: string, namespace: string, kind: string, name: string, signal: AbortSignal,
): Promise<ResourceDetailResponse> {
  const inventory = client.getQueryData<FederationClustersResponse>(['federation-clusters']);
  if (inventory?.resourceDetails) {
    const path = [namespace || '_', kind, name].map(encodeURIComponent).join('/');
    const query = new URLSearchParams({ cluster: clusterId });
    const detail = await fetchJSON<ResourceDetailResponse>(
      apiBase + '/federation/resources/' + path + '?' + query, { signal },
    );
    const r = detail.resource;
    if (r.clusterId !== clusterId || (r.namespace ?? '') !== namespace || r.kind !== kind || r.name !== name) {
      throw new Error('Resource response does not match the selected member and resource.');
    }
    return detail;
  }
  // Before member detail support, only the authorized graph carries member IDs.
  // Reuse the picker query, never an unqualified resource with the same name.
  const id = clusterId + ':' + [namespace, kind, name].join('/');
  const view = await client.fetchQuery({
    queryKey: ['federation-graph', [clusterId], 'resource'],
    queryFn: ({ signal }) => fetchFederationGraph([clusterId], 'resource', signal),
  });
  const node = view.nodes.find((n) => n.id === id && n.clusterId === clusterId);
  if (!node) throw new ApiError(404, 'not_found', 'resource not found: ' + id);
  const edges = view.edges.filter((e): e is Edge & ViewEdge =>
    Boolean(e.type) && e.from.startsWith(clusterId + ':') && e.to.startsWith(clusterId + ':'),
  );
  return {
    resource: { clusterId, namespace, kind, name },
    incoming: edges.filter((e) => e.to === id),
    outgoing: edges.filter((e) => e.from === id),
  };
}
