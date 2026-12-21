import { useEffect } from 'react';
import { Autocomplete, TextField } from '@mui/material';
import { useTranslation } from 'react-i18next';

import { useClusterGraph } from '../api/graph';
import { useAppDispatch, useAppSelector } from '../store';
import { setNamespace } from '../store/filterSlice';
import { useFederationGraph } from '../api/federation';
import { useClusterSelection } from '../shell/ClusterSelectionContext';

// NamespacePicker scopes namespace options to the selected member.
// Topology passes the visible members for the combined federation view.
export function NamespacePicker({ members }: { members?: string[] }) {
  const { selected } = useClusterSelection();

  const clusters = members ?? (selected ? [selected] : null);
  return clusters ? (
    <FederatedNamespaceOptions key={clusters.join(',')} clusters={clusters} />
  ) : (
    <ClusterNamespaceOptions />
  );
}

function ClusterNamespaceOptions() {
  const { data, isLoading } = useClusterGraph();

  const namespaces = (data?.nodes ?? [])
    .map((node) => node.id)
    .filter((id) => id && !id.startsWith('_'))
    .sort();

  return (
    <NamespaceOptions
      namespaces={namespaces}
      loading={isLoading}
    />
  );
}

function FederatedNamespaceOptions({ clusters }: { clusters: string[] }) {
  const { data, isLoading, isSuccess, isError } = useFederationGraph({
    clusters,
    level: 'resource',
  });

  // Namespace objects remain discoverable even when they have no
  // application workloads.
  const namespaces = isSuccess
    ? Array.from(
        new Set(
          (data?.nodes ?? [])
            .filter(
              (node) =>
                node.kind === 'Namespace' &&
                clusters.some((cluster) => node.id.startsWith(`${cluster}:/Namespace/`)),
            )
            .map((node) => node.name)
            .filter((name): name is string => Boolean(name)),
        ),
      ).sort()
    : [];

  return (
    <NamespaceOptions
      namespaces={namespaces}
      loading={isLoading}
      validateSelection={isSuccess}
      unavailable={isError}
    />
  );
}

interface NamespaceOptionsProps {
  namespaces: string[];
  loading: boolean;
  validateSelection?: boolean;
  unavailable?: boolean;
}

function NamespaceOptions({
  namespaces,
  loading,
  validateSelection = false,
  unavailable = false,
}: NamespaceOptionsProps) {
  const { t } = useTranslation('translation');
  const dispatch = useAppDispatch();
  const selected = useAppSelector((s) => s.filter.namespace);

  const invalid =
    validateSelection &&
    selected !== null &&
    !namespaces.includes(selected);

  // Preserve the selection while the new member inventory is loading.
  // Clear it only after a successful response establishes its absence.
  useEffect(() => {
    if (invalid) {
      dispatch(setNamespace(null));
    }
  }, [dispatch, invalid]);

  return (
    <Autocomplete
      sx={{ width: 320 }}
      options={namespaces}
      value={invalid || loading || unavailable ? null : selected}
      loading={loading}
      disabled={unavailable}
      onChange={(_, value) => dispatch(setNamespace(value))}
      renderInput={(params) => (
        <TextField
          {...params}
          label={t('filter.namespace.label')}
          placeholder={t('filter.namespace.all')}
          size="small"
          error={unavailable}
        />
      )}
    />
  );
}
