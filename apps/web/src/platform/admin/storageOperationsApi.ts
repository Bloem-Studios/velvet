import {
  deleteLibraryFilePhysical,
  listLibraryFiles,
  moveLibraryFile,
  recoverLibraryFile,
  removeLibraryFileMetadata,
  trashLibraryFile,
  type FileLocationList,
  type PhysicalFileOperation,
} from '../velvet/generated';
import { callVelvetSdk, compatibleVelvetSignal } from '../velvet/sdkTransport';

export type { FileLocationList as FileLocationPage } from '../velvet/generated';

export const listStorageFiles = async (
  libraryId: string,
  cursor?: string | null,
  signal?: AbortSignal
): Promise<FileLocationList> =>
  callVelvetSdk(() =>
    listLibraryFiles({
      path: { libraryId },
      query: { limit: 50, ...(cursor ? { cursor } : {}) },
      signal: compatibleVelvetSignal(signal),
      throwOnError: true,
    })
  );

export type StorageAction = 'move' | 'trash' | 'recover' | 'remove_metadata' | 'delete_physical';

const CONFIRMATIONS = {
  move: 'MOVE_FILE',
  trash: 'TRASH_MEDIA',
  recover: 'RECOVER_MEDIA',
  remove_metadata: 'REMOVE_METADATA_ONLY',
  delete_physical: 'DELETE_PHYSICAL_MEDIA',
} as const;

export const runStorageAction = async (
  libraryId: string,
  locationId: string,
  action: StorageAction,
  targetRelativePath?: string
): Promise<PhysicalFileOperation> => {
  const options = {
    path: { libraryId, locationId },
    body: {
      confirmation: CONFIRMATIONS[action],
      ...(targetRelativePath ? { targetRelativePath } : {}),
    },
    throwOnError: true as const,
  };
  switch (action) {
    case 'move':
      return callVelvetSdk(() => moveLibraryFile(options));
    case 'trash':
      return callVelvetSdk(() => trashLibraryFile(options));
    case 'recover':
      return callVelvetSdk(() => recoverLibraryFile(options));
    case 'remove_metadata':
      return callVelvetSdk(() => removeLibraryFileMetadata(options));
    case 'delete_physical':
      return callVelvetSdk(() => deleteLibraryFilePhysical(options));
  }
};
