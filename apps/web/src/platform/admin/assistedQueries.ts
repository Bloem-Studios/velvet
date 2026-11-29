import { defineAdminMutation } from './adminMutation';
import {
  applyAssistedPreview,
  createAutoTagPreview,
  createFilenamePreview,
  type AssistedPreview,
  type AutoTagPreviewInput,
} from './assistedApi';
import { refreshOperationalJobs } from './jobsQueries';

// Assisted curation reads its applied job through jobsQueries.operationalJobQuery.

export type AssistedPreviewRequest =
  | { mode: 'filename'; libraryId: string; sceneIds: string[] }
  | { mode: 'auto_tag'; libraryId: string; input: AutoTagPreviewInput };

/** Previews are dry runs; nothing cached changes. */
export const createAssistedPreviewMutation = defineAdminMutation({
  mutationFn: (request: AssistedPreviewRequest) =>
    request.mode === 'filename'
      ? createFilenamePreview(request.libraryId, request.sceneIds)
      : createAutoTagPreview(request.libraryId, request.input),
});

export const applyAssistedPreviewMutation = defineAdminMutation({
  mutationFn: ({ libraryId, preview }: { libraryId: string; preview: AssistedPreview }) =>
    applyAssistedPreview(
      libraryId,
      preview.id,
      `assisted-${preview.id}-${preview.evidenceDigest.slice(0, 16)}`
    ),
  // Applying queues an operational job that Activity lists.
  onSuccess: (client) => {
    void refreshOperationalJobs(client);
  },
});
