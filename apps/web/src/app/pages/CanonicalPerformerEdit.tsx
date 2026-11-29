import React, { useState } from 'react';
import { useNavigate, useParams, useSearch, useBlocker } from '@tanstack/react-router';
import { useQuery, useQueryClient } from '@tanstack/react-query';
import { Tab, TabGroup, TabList, TabPanel, TabPanels } from '@headlessui/react';
import { t } from '@lingui/core/macro';

import { getCatalogEntity } from '../../platform/admin/catalogEntitiesApi';
import { queryKeys } from '../../platform/query/keys';
import { refreshCatalogEntity } from '../../platform/admin/catalogEntitiesQueries';
import { usePerformerDetailsForm } from '../../hooks/usePerformerDetailsForm';
import { PerformerDetailInputs } from '../../components/PerformerBodyFields';
import CatalogEntityMerge from '../../components/CatalogEntityMerge';
import PerformerSplits from '../../components/PerformerSplits';
import EntityMetadataRefresh, {
  PerformerPhotoPicker,
} from '../../components/EntityMetadataRefresh';
import PerformerGalleryPulls from '../../components/PerformerGalleryPulls';
import ModalDialogShell from '../../components/ModalDialogShell';
import EditorPageActions, { type EditorPageActionsProps } from '../../components/EditorPageActions';
import UnsavedChangesBar from '../../components/UnsavedChangesBar';
import PolicyImage from '../../components/PolicyImage';
import ArtworkFramingEditor from '../../components/ArtworkFramingEditor';
import { useScopedClientPolicy } from '../context/ClientPolicyProvider';
import { librariesQueryOptions, resolveLibraryId } from '../../platform/velvet/librarySelection';

const CanonicalPerformerEdit: React.FC = () => {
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
  const form = usePerformerDetailsForm(libraryId, id, entityQuery.data);
  const {
    values: { name, description },
    save,
    dirty,
  } = form;
  const [section, setSection] = useState(0);
  const [headerActions, setHeaderActions] = useState<HTMLDivElement | null>(null);
  const blocker = useBlocker({
    shouldBlockFn: () => dirty || save.isPending,
    enableBeforeUnload: dirty || save.isPending,
    withResolver: true,
  });
  const close = () => void navigate({ to: '/performer/$id', params: { id }, search: {} });

  if (librariesQuery.isLoading || entityQuery.isLoading || !libraryId) {
    return (
      <p role="status" className="px-4 py-12 text-center text-sm text-pearl-400">{t`Loading…`}</p>
    );
  }
  if (librariesQuery.isError || entityQuery.isError || !entity || entity.kind !== 'performer') {
    return (
      <p
        role="alert"
        className="px-4 py-12 text-center text-sm text-crimson-300"
      >{t`This performer could not be loaded.`}</p>
    );
  }

  const tabs = [t`Details`, t`Metadata`, t`Artwork`];
  const actions: EditorPageActionsProps = {
    formId: 'performer-edit-details',
    dirty,
    saving: save.isPending,
    canSave: Boolean(name.trim()),
    onClose: close,
    onSave: () => setSection(0),
  };
  return (
    <>
      <article
        aria-label={t`Edit performer`}
        className="mx-auto w-full max-w-5xl px-4 py-6 sm:px-6"
      >
        <button
          type="button"
          onClick={close}
          className="mb-4 min-h-[44px] text-sm text-pearl-300 underline-offset-4 hover:underline focus-visible:ring-2 focus-visible:ring-crimson-400"
        >{t`Back to performer`}</button>
        <header className="mb-6 flex flex-wrap items-center justify-between gap-x-4 gap-y-3">
          <div className="flex min-w-0 items-center gap-4">
            {entity.artworkState === 'ready' && entity.artworkUrl && (
              <PolicyImage
                allowed={clientPolicy.imagesAllowed}
                src={entity.artworkUrl}
                alt=""
                className="h-16 w-16 shrink-0 rounded object-cover"
              />
            )}
            <div className="min-w-0">
              <h1 className="text-2xl font-semibold text-pearl-50">{t`Edit performer`}</h1>
              <p className="mt-1 break-words text-sm text-pearl-300">{entity.name}</p>
            </div>
          </div>
          <div ref={setHeaderActions} className="ms-auto">
            <EditorPageActions {...actions} />
          </div>
        </header>

        <TabGroup selectedIndex={section} onChange={setSection}>
          <TabList
            aria-label={t`Performer editor sections`}
            className="flex gap-1 overflow-x-auto border-b border-noir-700"
          >
            {tabs.map((label) => (
              <Tab
                key={label}
                className="min-h-[44px] border-b-2 border-transparent px-3 text-sm text-pearl-400 outline-none hover:text-pearl-100 data-[selected]:border-crimson-500 data-[selected]:text-pearl-50 focus-visible:ring-2 focus-visible:ring-crimson-400"
              >
                {label}
              </Tab>
            ))}
          </TabList>
          <TabPanels>
            <TabPanel unmount={false} className="py-5">
              <form
                id="performer-edit-details"
                onSubmit={(event) => {
                  event.preventDefault();
                  if (dirty && name.trim()) save.mutate();
                }}
              >
                <section aria-labelledby="performer-edit-general">
                  <h2
                    id="performer-edit-general"
                    className="text-sm font-medium text-pearl-200"
                  >{t`General`}</h2>
                  <label className="mt-3 block text-sm text-pearl-400">
                    {t`Name`}
                    <input
                      autoFocus
                      required
                      maxLength={240}
                      value={name}
                      disabled={save.isPending}
                      onChange={(event) => {
                        form.setValue('name', event.target.value);
                      }}
                      className="mt-2 min-h-[44px] w-full rounded-md border border-noir-600 bg-noir-900 px-3 text-pearl-100 outline-none focus:border-crimson-500 focus:ring-1 focus:ring-crimson-500 disabled:opacity-50"
                    />
                  </label>
                  <label className="mt-5 block text-sm text-pearl-400">
                    {t`Description`}
                    <textarea
                      rows={6}
                      maxLength={16384}
                      value={description}
                      disabled={save.isPending}
                      onChange={(event) => {
                        form.setValue('description', event.target.value);
                      }}
                      className="mt-2 w-full rounded-md border border-noir-600 bg-noir-900 px-3 py-2 text-pearl-100 outline-none focus:border-crimson-500 focus:ring-1 focus:ring-crimson-500 disabled:opacity-50"
                    />
                  </label>
                </section>
                <PerformerDetailInputs form={form} />
                {save.isError && (
                  <p role="alert" className="mt-4 text-sm text-crimson-300">
                    {save.error.message}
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
                kind="performer"
              />
              <PerformerSplits
                libraryId={libraryId}
                entityId={id}
                onJoined={(survivorId) =>
                  void navigate({
                    to: '/performer/$id/edit',
                    params: { id: survivorId },
                    search: { library: libraryId },
                  })
                }
              />
            </TabPanel>
            <TabPanel unmount={false} className="py-5">
              <EntityMetadataRefresh
                libraryId={libraryId}
                entityId={id}
                entityName={entity.name}
                imagesAllowed={clientPolicy.imagesAllowed}
                entityKind="performer"
                externalAliases={entityQuery.data?.externalAliases ?? []}
                externalAliasDetails={entityQuery.data?.externalAliasDetails}
                externalAliasDetailsIncomplete={entityQuery.data?.externalAliasDetailsIncomplete}
                showPortraitPicker={false}
                compactProviders
              />
            </TabPanel>
            <TabPanel unmount={false} className="py-5">
              <p className="mb-5 text-sm text-pearl-400">{t`Artwork changes apply immediately. They do not save your manual edits.`}</p>
              <ArtworkFramingEditor
                showCurrentArtwork
                target={{ libraryId, targetKind: 'performer', targetId: id, role: 'portrait' }}
                imagesAllowed={clientPolicy.imagesAllowed}
                onChanged={() => refreshCatalogEntity(queryClient, libraryId, 'performer', id)}
              />
              <PerformerPhotoPicker libraryId={libraryId} performerId={id} />
              {clientPolicy.galleriesAllowed && (
                <PerformerGalleryPulls
                  key={id}
                  libraryId={libraryId}
                  performerId={id}
                  externalAliases={entityQuery.data?.externalAliases ?? []}
                />
              )}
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

export default CanonicalPerformerEdit;
