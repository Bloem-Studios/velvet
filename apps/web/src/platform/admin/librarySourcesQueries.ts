import { queryOptions, type QueryClient } from '@tanstack/react-query';

import { queryKeys } from '../query/keys';
import { librariesQueryOptions, refreshLibraries } from '../velvet/librarySelection';
import { defineAdminMutation } from './adminMutation';
import {
  browseSourceDirectories,
  createLibrary,
  createLibrarySource,
  deleteLibrary,
  deleteLibrarySource,
  listLibrarySources,
  updateLibrarySource,
  type CreateLibraryInput,
  type Library,
  type CreateLibrarySourceInput,
  type LibrarySource,
  type UpdateLibrarySourceInput,
} from './librarySourcesApi';

// Libraries are read through librarySelection (one cached list for browse and admin); this
// module owns the admin writes to that list and the per-library location reads and writes.

export const librarySourcesQuery = (libraryId: string | null | undefined) =>
  queryOptions({
    queryKey: queryKeys.librarySources(libraryId ?? 'none'),
    queryFn: ({ signal }) => listLibrarySources(libraryId!, signal),
    enabled: Boolean(libraryId),
  });

export const sourceDirectoriesQuery = (path: string | undefined) =>
  queryOptions({
    queryKey: queryKeys.sourceDirectories(path),
    queryFn: ({ signal }) => browseSourceDirectories(path, signal),
    staleTime: 5_000,
  });

const librariesKey = librariesQueryOptions().queryKey;

export const createLibraryMutation = defineAdminMutation({
  mutationFn: (input: CreateLibraryInput) => createLibrary(input),
  onSuccess: (client, created) => {
    client.setQueryData<Library[]>(librariesKey, (current = []) => [
      ...current.filter((library) => library.id !== created.id),
      created,
    ]);
    void refreshLibraries(client);
  },
});

export const deleteLibraryMutation = defineAdminMutation({
  mutationFn: ({ libraryId, confirm }: { libraryId: string; confirm?: boolean }) =>
    deleteLibrary(libraryId, { confirm }),
  onSuccess: (client, _result, { libraryId }) => {
    client.setQueryData<Library[]>(librariesKey, (current = []) =>
      current.filter((library) => library.id !== libraryId)
    );
    void refreshLibraries(client);
  },
});

const putSource = (
  client: QueryClient,
  libraryId: string,
  update: (current: LibrarySource[]) => LibrarySource[]
): void => {
  client.setQueryData<LibrarySource[]>(queryKeys.librarySources(libraryId), (current = []) =>
    update(current)
  );
};

export const createLibrarySourceMutation = defineAdminMutation({
  mutationFn: ({ libraryId, input }: { libraryId: string; input: CreateLibrarySourceInput }) =>
    createLibrarySource(libraryId, input),
  onSuccess: (client, created) =>
    putSource(client, created.libraryId, (current) => [
      ...current.filter((source) => source.id !== created.id),
      created,
    ]),
});

export const updateLibrarySourceMutation = defineAdminMutation({
  mutationFn: ({
    libraryId,
    id,
    input,
  }: {
    libraryId: string;
    id: string;
    input: UpdateLibrarySourceInput;
  }) => updateLibrarySource(libraryId, id, input),
  onSuccess: (client, updated) =>
    putSource(client, updated.libraryId, (current) =>
      current.map((source) => (source.id === updated.id ? updated : source))
    ),
});

export const deleteLibrarySourceMutation = defineAdminMutation({
  mutationFn: ({ libraryId, id }: { libraryId: string; id: string }) =>
    deleteLibrarySource(libraryId, id),
  onSuccess: (client, _result, { libraryId, id }) =>
    putSource(client, libraryId, (current) => current.filter((source) => source.id !== id)),
});
