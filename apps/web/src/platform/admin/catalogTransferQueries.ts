import type { QueryClient } from '@tanstack/react-query';

import { queryKeys } from '../query/keys';
import type {
  PortableCatalogSnapshot,
  StashConnectionApplyRequestWritable,
  StashImportRequest,
} from '../velvet/generated';
import { defineAdminMutation } from './adminMutation';
import { importCatalog } from './catalogTransferApi';
import { refreshOperationalJobs } from './jobsQueries';
import { applyStashConnection, applyStashImport } from './stashImportApi';

// Export, connection tests, and plans only read; they go straight to their API modules.
// The writes below commit catalog changes into a library.

const refreshImportedLibrary = (client: QueryClient, libraryId: string): void => {
  for (const kind of ['performer', 'studio', 'tag'] as const) {
    void client.invalidateQueries({ queryKey: queryKeys.entityDirectory(libraryId, kind) });
  }
  void client.invalidateQueries({ queryKey: queryKeys.adminCatalogEntitiesRoot(libraryId) });
  void refreshOperationalJobs(client);
};

export interface ImportCatalogVariables {
  libraryId: string;
  value: PortableCatalogSnapshot;
  dryRun: boolean;
  sourceRemap: Record<string, string>;
  pathRemap: Record<string, string>;
}

export const importCatalogMutation = defineAdminMutation({
  mutationFn: (variables: ImportCatalogVariables) =>
    importCatalog(
      variables.libraryId,
      variables.value,
      variables.dryRun,
      variables.sourceRemap,
      variables.pathRemap
    ),
  onSuccess: (client, _receipt, { libraryId, dryRun }) => {
    if (!dryRun) refreshImportedLibrary(client, libraryId);
  },
});

export type StashMigration =
  | { kind: 'archive'; request: StashImportRequest }
  | { kind: 'connection'; request: StashConnectionApplyRequestWritable };

export const applyStashMigrationMutation = defineAdminMutation({
  mutationFn: ({ libraryId, migration }: { libraryId: string; migration: StashMigration }) =>
    migration.kind === 'archive'
      ? applyStashImport(libraryId, migration.request)
      : applyStashConnection(libraryId, migration.request),
  onSuccess: (client, _result, { libraryId }) => refreshImportedLibrary(client, libraryId),
});
