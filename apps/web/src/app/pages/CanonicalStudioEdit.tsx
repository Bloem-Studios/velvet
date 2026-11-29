import React, { useEffect, useMemo, useState } from 'react';
import { useNavigate, useParams, useSearch, useBlocker } from '@tanstack/react-router';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { Tab, TabGroup, TabList, TabPanel, TabPanels } from '@headlessui/react';
import { t } from '@lingui/core/macro';

import {
  getCatalogEntity,
  listCatalogEntityDirectorySummary,
  updateCatalogEntity,
} from '../../platform/admin/catalogEntitiesApi';
import { queryKeys } from '../../platform/query/keys';
import { refreshCatalogEntity } from '../../platform/admin/catalogEntitiesQueries';
import CatalogEntityMerge from '../../components/CatalogEntityMerge';
import CatalogRelationshipField from '../../components/CatalogRelationshipField';
import EntityMetadataRefresh from '../../components/EntityMetadataRefresh';
import ModalDialogShell from '../../components/ModalDialogShell';
import EditorPageActions, { type EditorPageActionsProps } from '../../components/EditorPageActions';
import UnsavedChangesBar from '../../components/UnsavedChangesBar';
import StudioArtwork from '../../components/StudioArtwork';
import StudioArtworkPicker from '../../components/StudioArtworkPicker';
import StudioLogo from '../../components/StudioLogo';
import { useScopedClientPolicy } from '../context/ClientPolicyProvider';
import { librariesQueryOptions, resolveLibraryId } from '../../platform/velvet/librarySelection';

const CanonicalStudioEdit: React.FC = () => {
  const { id = '' } = useParams({ strict: false });
  const search = useSearch({ strict: false }) as Record<string, unknown>;
  const navigate = useNavigate();
  const queryClient = useQueryClient();
  const librariesQuery = useQuery(librariesQueryOptions());
  const libraryId = resolveLibraryId(
    librariesQuery.data,
    typeof search.library === 'string' ? search.library : ''
  );
  const clientPolicy = useScopedClientPolicy(libraryId);
  const entityKey = queryKeys.catalogEntity(libraryId, id);
  const entityQuery = useQuery({
    queryKey: entityKey,
    queryFn: ({ signal }) => getCatalogEntity(libraryId, id, signal),
    enabled: Boolean(libraryId && id),
  });
  const entity = entityQuery.data?.entity;
  const [parentId, setParentId] = useState('');
  const [parentTouched, setParentTouched] = useState(false);
  const [parentQuery, setParentQuery] = useState('');
  const [pickedParent, setPickedParent] = useState<{ id: string; name: string } | null>(null);
  // Parent candidates are searched on the server, 12 at a time, once there is text.
  const studiosQuery = useQuery({
    queryKey: queryKeys.entityDirectorySummary(libraryId, 'studio', {
      q: parentQuery.trim(),
      limit: 13,
    }),
    queryFn: ({ signal }) =>
      listCatalogEntityDirectorySummary(libraryId, 'studio', signal, {
        limit: 13,
        q: parentQuery,
      }),
    enabled: Boolean(libraryId) && parentQuery.trim() !== '',
    staleTime: 60_000,
  });
  const [section, setSection] = useState(0);
  const [headerActions, setHeaderActions] = useState<HTMLDivElement | null>(null);
  const savedParentId = entity?.parentId ?? '';
  const dirty = Boolean(entity && parentTouched && parentId !== savedParentId);

  useEffect(() => {
    if (!parentTouched) setParentId(savedParentId);
  }, [parentTouched, savedParentId]);

  const parentOptions = useMemo(() => {
    if (!parentQuery.trim()) return [];
    return (studiosQuery.data?.items ?? [])
      .filter((studio) => studio.id !== id && studio.id !== parentId)
      .slice(0, 12)
      .map(({ id: studioId, name }) => ({ id: studioId, name }));
  }, [id, parentId, parentQuery, studiosQuery.data]);
  const namedParents = useMemo(() => {
    const named = new Map<string, { id: string; name: string }>();
    const current = entityQuery.data?.parent;
    if (current) named.set(current.id, { id: current.id, name: current.name });
    if (pickedParent) named.set(pickedParent.id, pickedParent);
    parentOptions.forEach((option) => named.set(option.id, option));
    return Array.from(named.values());
  }, [entityQuery.data?.parent, parentOptions, pickedParent]);

  const save = useMutation({
    mutationFn: () => updateCatalogEntity(libraryId, id, { parentId }),
    onSuccess: (updated) => {
      queryClient.setQueryData(entityKey, (current: typeof entityQuery.data) =>
        current
          ? {
              ...current,
              entity: updated,
              // Kept when unchanged; a new parent is read back by the refresh below.
              parent: current.parent?.id === updated.parentId ? current.parent : null,
            }
          : current
      );
      setParentId(updated.parentId ?? '');
      setParentTouched(false);
      refreshCatalogEntity(queryClient, libraryId, 'studio', id);
    },
  });
  const blocker = useBlocker({
    shouldBlockFn: () => dirty || save.isPending,
    enableBeforeUnload: dirty || save.isPending,
    withResolver: true,
  });
  const close = () => void navigate({ to: '/studio/$id', params: { id }, search: {} });

  if (librariesQuery.isLoading || entityQuery.isLoading || !libraryId) {
    return (
      <p role="status" className="px-4 py-12 text-center text-sm text-pearl-400">{t`Loading…`}</p>
    );
  }
  if (librariesQuery.isError || entityQuery.isError || !entity || entity.kind !== 'studio') {
    return (
      <p role="alert" className="px-4 py-12 text-center text-sm text-crimson-300">
        {t`The catalog could not be loaded.`}
      </p>
    );
  }

  const tabs = [t`Details`, t`Metadata`, t`Artwork`];
  const actions: EditorPageActionsProps = {
    formId: 'studio-edit-details',
    dirty,
    saving: save.isPending,
    onClose: close,
    onSave: () => setSection(0),
  };
  return (
    <>
      <article
        aria-label={`${t`Edit`} ${t`Studio`}`}
        className="mx-auto w-full max-w-6xl px-4 py-4 sm:px-6"
      >
        <button
          type="button"
          onClick={close}
          className="mb-2 min-h-[44px] text-sm text-pearl-300 underline-offset-4 hover:underline focus-visible:ring-2 focus-visible:ring-crimson-400"
        >
          {t`Back to studio`}
        </button>
        <header className="mb-3 flex flex-wrap items-center justify-between gap-x-4 gap-y-3">
          <div className="flex min-w-0 items-center gap-4">
            <button
              type="button"
              onClick={() => setSection(2)}
              aria-label={t`Choose logo`}
              className="h-16 w-28 shrink-0 overflow-hidden rounded border border-noir-600 bg-noir-900 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-crimson-400"
            >
              {entity.artworkState === 'ready' && entity.artworkUrl ? (
                // A 112x64 wide spot: the logo, a dark one on its plate.
                <span className="flex h-full w-full items-center justify-center p-1">
                  <StudioLogo
                    allowed={clientPolicy.imagesAllowed}
                    src={entity.artworkUrl}
                    tone={entity.artworkTone}
                    alt=""
                    className="max-h-full max-w-full object-contain"
                  />
                </span>
              ) : entity.markUrl ? (
                <StudioArtwork
                  studio={entity}
                  size={64}
                  surface="wide"
                  allowed={clientPolicy.imagesAllowed}
                  className="h-full w-full p-1"
                />
              ) : (
                <span className="flex h-full items-center justify-center px-2 text-center text-xs text-pearl-400">
                  {t`Choose logo`}
                </span>
              )}
            </button>
            <div className="min-w-0">
              <h1 className="text-2xl font-semibold text-pearl-50">
                {t`Edit`} {t`Studio`}
              </h1>
              <p className="mt-1 break-words text-sm text-pearl-300">{entity.name}</p>
            </div>
          </div>
          <div ref={setHeaderActions} className="ms-auto">
            <EditorPageActions {...actions} />
          </div>
        </header>

        <TabGroup
          selectedIndex={section}
          onChange={setSection}
          className="flex min-h-0 flex-1 flex-col"
        >
          <TabList
            aria-label={`${t`Edit`} ${t`Studio`}`}
            className="flex shrink-0 gap-1 overflow-x-auto border-b border-noir-700 px-4 sm:px-6"
          >
            {tabs.map((label) => (
              <Tab
                key={label}
                className="min-h-[44px] border-b-2 border-transparent px-3 text-sm text-pearl-400 outline-none transition-colors hover:text-pearl-100 data-[selected]:border-crimson-500 data-[selected]:text-pearl-50 focus-visible:ring-2 focus-visible:ring-crimson-400"
              >
                {label}
              </Tab>
            ))}
          </TabList>
          <TabPanels className="flex min-h-0 flex-1 flex-col">
            <TabPanel unmount={false} className="py-5">
              <form
                id="studio-edit-details"
                onSubmit={(event) => {
                  event.preventDefault();
                  if (dirty) save.mutate();
                }}
              >
                <section aria-labelledby="studio-edit-parent">
                  <h2 id="studio-edit-parent" className="text-sm font-medium text-pearl-200">
                    {t`Parent studio`}
                  </h2>
                  <CatalogRelationshipField
                    label={t`Parent studio`}
                    multiple={false}
                    immediate={false}
                    selectedIds={parentId ? [parentId] : []}
                    entities={namedParents}
                    results={parentOptions}
                    search={parentQuery}
                    isLoading={studiosQuery.isLoading}
                    isError={studiosQuery.isError}
                    disabled={save.isPending}
                    onSearch={setParentQuery}
                    onChange={(ids) => {
                      setParentTouched(true);
                      setParentId(ids[0] ?? '');
                      setPickedParent(namedParents.find((option) => option.id === ids[0]) ?? null);
                    }}
                    onRetry={() => studiosQuery.refetch()}
                  />
                </section>
                {save.isError && (
                  <p role="alert" className="mt-4 text-sm text-crimson-300">
                    {t`Changes could not be saved. Try again.`}
                  </p>
                )}
                {save.isSuccess && !dirty && (
                  <p role="status" className="mt-4 text-sm text-emerald-300">{t`Changes saved.`}</p>
                )}
              </form>
              <CatalogEntityMerge
                libraryId={libraryId}
                destinationId={id}
                destinationName={entity.name}
                kind="studio"
              />
            </TabPanel>
            <TabPanel unmount={false} className="min-h-0 flex-1 overflow-y-auto px-4 py-3 sm:px-6">
              <EntityMetadataRefresh
                libraryId={libraryId}
                entityId={id}
                entityName={entity.name}
                imagesAllowed={clientPolicy.imagesAllowed}
                entityKind="studio"
                externalAliases={entityQuery.data?.externalAliases ?? []}
                externalAliasDetails={entityQuery.data?.externalAliasDetails}
                externalAliasDetailsIncomplete={entityQuery.data?.externalAliasDetailsIncomplete}
                compactProviders
              />
            </TabPanel>
            <TabPanel unmount={false} className="py-5">
              <p className="mb-5 text-sm text-pearl-400">{t`Logo and mark changes apply immediately. They do not save your manual edits.`}</p>
              <div className="space-y-8">
                <StudioArtworkPicker
                  libraryId={libraryId}
                  studioId={id}
                  role="logo"
                  imagesAllowed={clientPolicy.imagesAllowed}
                />
                <StudioArtworkPicker
                  libraryId={libraryId}
                  studioId={id}
                  role="mark"
                  studio={entity}
                  imagesAllowed={clientPolicy.imagesAllowed}
                />
              </div>
            </TabPanel>
          </TabPanels>
        </TabGroup>
        <UnsavedChangesBar {...actions} headerActions={headerActions} />
      </article>
      <ModalDialogShell
        isOpen={blocker.status === 'blocked'}
        title={save.isPending ? t`Saving changes` : t`Discard unsaved changes?`}
        closeLabel={t`Close confirmation`}
        onClose={() => blocker.reset?.()}
      >
        <div className="px-4 py-5 sm:px-6">
          <p className="text-sm text-pearl-300">
            {save.isPending
              ? t`Wait for saving to finish before leaving this page.`
              : t`Your manual edits have not been saved. Artwork and matching actions already submitted will not be undone.`}
          </p>
          <div className="mt-6 flex flex-wrap justify-end gap-3">
            <button
              type="button"
              autoFocus
              onClick={() => blocker.reset?.()}
              className="min-h-[44px] rounded-md border border-noir-600 px-4 text-sm text-pearl-200 hover:bg-noir-700 focus-visible:ring-2 focus-visible:ring-crimson-400"
            >{t`Keep editing`}</button>
            {!save.isPending && (
              <button
                type="button"
                onClick={() => blocker.proceed?.()}
                className="min-h-[44px] rounded-md bg-crimson-600 px-4 text-sm text-pearl-50 hover:bg-crimson-500 focus-visible:ring-2 focus-visible:ring-crimson-400"
              >{t`Discard changes`}</button>
            )}
          </div>
        </div>
      </ModalDialogShell>
    </>
  );
};

export default CanonicalStudioEdit;
