import { fireEvent, render, screen } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';

import { fetchMemberResource } from '../api/federation';
import { ApiError, fetchJSON } from '../api/client';
import { BlastRadiusProvider, useBlastRadius } from '../shell/BlastRadiusContext';
import { NodeDetailPanel } from './NodeDetailPanel';

jest.mock('../api/client', () => ({ ...jest.requireActual('../api/client'), fetchJSON: jest.fn() }));

function Selected() {
  const blast = useBlastRadius();
  return <output>{blast.active ? `${blast.rootId} ${blast.direction} ${blast.depth}` : 'inactive'}</output>;
}

test('aggregated nodes cannot start analysis and federated resources never fetch unscoped details', async () => {
  const client = new QueryClient();
  client.setQueryData(['federation-clusters'], { resourceDetails: true, clusters: ['east'] });
  const fetchMock = jest.mocked(fetchJSON);
  fetchMock.mockReset();
  const wrap = (concrete: boolean) => <QueryClientProvider client={client}><BlastRadiusProvider><NodeDetailPanel nodeId="east:demo/ConfigMap/settings" concrete={concrete} /><Selected /></BlastRadiusProvider></QueryClientProvider>;
  const { rerender } = render(wrap(false));
  expect(screen.queryByRole('button', { name: /Analyze impact/ })).not.toBeInTheDocument();
  expect(fetchMock).not.toHaveBeenCalled();
  fetchMock.mockResolvedValue({
    resource: { clusterId: 'east', namespace: 'demo', kind: 'ConfigMap', name: 'settings' },
    incoming: [{ from: 'east:demo/Pod/api', to: 'east:demo/ConfigMap/settings', type: 'USES_CONFIGMAP' }],
    outgoing: [],
  });
  rerender(wrap(true));
  expect(await screen.findByText(/east:demo\/Pod\/api/)).toBeVisible();
  fireEvent.click(screen.getByRole('button', { name: /Analyze impact/ }));
  expect(screen.getByText('east:demo/ConfigMap/settings dependents 5')).toBeInTheDocument();
  expect(fetchMock).toHaveBeenCalledTimes(1);
  expect(fetchMock.mock.calls[0][0]).toBe('/api/v1/federation/resources/demo/ConfigMap/settings?cluster=east');
});


test.each([403, 404])('member detail HTTP %i does not trigger a fallback', async (status) => {
  const client = new QueryClient();
  client.setQueryData(['federation-clusters'], { resourceDetails: true, clusters: ['region-a'] });
  const error = new ApiError(status, 'unknown', 'Unavailable');
  const fetchMock = jest.mocked(fetchJSON).mockReset().mockRejectedValue(error);
  await expect(fetchMemberResource(client, 'region-a', '', 'ClusterRole', 'system:node', new AbortController().signal)).rejects.toBe(error);
  expect(fetchMock).toHaveBeenCalledTimes(1);
  expect(fetchMock.mock.calls[0][0]).toBe('/api/v1/federation/resources/_/ClusterRole/system%3Anode?cluster=region-a');
});

test('older servers use only the selected member graph and its local edges', async () => {
  const client = new QueryClient();
  const id = 'region-a:tools/ConfigMap/settings';
  const local = { from: 'region-a:tools/Pod/api', to: id, type: 'USES_CONFIGMAP' };
  const fetchMock = jest.mocked(fetchJSON).mockReset().mockResolvedValue({
    nodes: [{ id, clusterId: 'region-a', kind: 'ConfigMap', name: 'settings', namespace: 'tools' }],
    edges: [local, { ...local, from: 'region-ab:tools/Pod/api' }],
  });
  const detail = await fetchMemberResource(client, 'region-a', 'tools', 'ConfigMap', 'settings', new AbortController().signal);
  expect(fetchMock.mock.calls[0][0]).toBe('/api/v1/federation/graph?cluster=region-a&level=resource');
  expect(detail.incoming).toEqual([local]);
  expect(detail.resource.clusterId).toBe('region-a');
});
