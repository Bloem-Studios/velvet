import React, { useEffect, useState } from 'react';
import { t } from '@lingui/core/macro';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';

import {
  listCatalogEntityDirectorySummary,
  updateCatalogEntity,
} from '../platform/admin/catalogEntitiesApi';
import {
  catalogEntityGraphQuery,
  refreshCatalogEntity,
} from '../platform/admin/catalogEntitiesQueries';
import { queryKeys } from '../platform/query/keys';
import CatalogRelationshipField from './CatalogRelationshipField';
import EntityMetadataRefresh from './EntityMetadataRefresh';
import ModalDialogShell from './ModalDialogShell';
import PerformerBodyFields from './PerformerBodyFields';

interface CatalogEntityEditDialogProps {
  isOpen: boolean;
  entityId: string;
  entityName: string;
  entityKind: 'performer' | 'studio';
  libraryId: string;
  onClose: () => void;
}

const CatalogEntityEditDialog: React.FC<CatalogEntityEditDialogProps> = ({
  isOpen,
  entityId,
  entityName,
  entityKind,
  libraryId,
  onClose,
}) => {
  const title = `${t`Edit`} ${entityKind === 'performer' ? t`Performer` : t`Studio`}`;
  const queryClient = useQueryClient();
  const [parentId, setParentId] = useState('');
  const entityQuery = useQuery({
    ...catalogEntityGraphQuery(libraryId, entityId),
    enabled: Boolean(libraryId && entityId) && isOpen && entityKind === 'studio',
  });
  useEffect(() => {
    setParentId(entityQuery.data?.entity.parentId ?? '');
  }, [entityQuery.data]);
  // The parent studio is searched on the server, 20 at a time, not read from the whole
  // directory.
  const [parentSearch, setParentSearch] = useState('');
  const studiosQuery = useQuery({
    queryKey: queryKeys.entityDirectorySummary(libraryId, 'studio', {
      q: parentSearch.trim(),
      limit: 20,
    }),
    queryFn: ({ signal }) =>
      listCatalogEntityDirectorySummary(libraryId, 'studio', signal, {
        limit: 20,
        q: parentSearch,
      }),
    enabled: isOpen && entityKind === 'studio',
    staleTime: 60_000,
  });
  const parentOptions = (studiosQuery.data?.items ?? [])
    .filter((studio) => studio.id !== entityId)
    .map(({ id, name }) => ({ id, name }));
  const currentParent = entityQuery.data?.parent;
  const namedParents = currentParent
    ? [{ id: currentParent.id, name: currentParent.name }, ...parentOptions]
    : parentOptions;
  const saveParent = useMutation({
    mutationFn: () => updateCatalogEntity(libraryId, entityId, { parentId }),
    onSuccess: () => refreshCatalogEntity(queryClient, libraryId, 'studio', entityId),
  });

  return (
    <ModalDialogShell
      isOpen={isOpen}
      title={title}
      subtitle={entityName}
      closeLabel={t`Close`}
      closeOnBackdropClick
      maxWidthClass="max-w-xl"
      onClose={onClose}
    >
      <div className="min-h-0 flex-1 overflow-y-auto overscroll-contain px-4 py-5 sm:px-6">
        {entityKind === 'performer' && (
          <PerformerBodyFields libraryId={libraryId} entityId={entityId} />
        )}
        {entityKind === 'studio' && (
          <form
            className="mb-6 grid gap-3"
            onSubmit={(event) => {
              event.preventDefault();
              saveParent.mutate();
            }}
          >
            <CatalogRelationshipField
              label={t`Parent studio`}
              multiple={false}
              selectedIds={parentId ? [parentId] : []}
              entities={namedParents}
              results={parentOptions}
              search={parentSearch}
              isLoading={studiosQuery.isLoading}
              isError={studiosQuery.isError}
              disabled={saveParent.isPending}
              immediate
              onSearch={setParentSearch}
              onChange={(ids) => setParentId(ids[0] ?? '')}
              onRetry={() => void studiosQuery.refetch()}
            />
            {saveParent.error && (
              <p role="alert" className="text-sm text-crimson-300">
                {saveParent.error.message}
              </p>
            )}
            <button
              type="submit"
              disabled={saveParent.isPending}
              className="min-h-[44px] justify-self-start rounded-md bg-crimson-600 px-4 text-sm font-medium text-pearl-50 hover:bg-crimson-500 disabled:opacity-50"
            >
              {saveParent.isPending ? t`Saving…` : t`Save parent studio`}
            </button>
          </form>
        )}
        <EntityMetadataRefresh
          libraryId={libraryId}
          entityId={entityId}
          entityName={entityName}
          entityKind={entityKind}
        />
      </div>
      <footer className="flex shrink-0 justify-end border-t border-noir-700 px-4 py-4 sm:px-6">
        <button
          type="button"
          onClick={onClose}
          className="min-h-[44px] rounded-md border border-noir-600 px-4 text-sm text-pearl-300 transition-colors hover:bg-noir-700 hover:text-pearl-50 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-crimson-400"
        >
          {t`Done`}
        </button>
      </footer>
    </ModalDialogShell>
  );
};

export default CatalogEntityEditDialog;
