import {
  applyAssistedPreview as sdkApplyAssistedPreview,
  createAutoTagPreview as sdkCreateAutoTagPreview,
  createFilenamePreview as sdkCreateFilenamePreview,
  getAssistedPreview as sdkGetAssistedPreview,
  type AssistedPreview,
  type AutoTagPreviewRequest,
} from '../velvet/generated';
import { callVelvetSdk, compatibleVelvetSignal } from '../velvet/sdkTransport';
import type { OperationalJob } from './jobsApi';

export type {
  AssistedConsequences,
  AssistedPreview,
  AssistedPreviewCounts,
  AssistedPreviewType,
  AssistedProposal,
  AssistedProposalEvidence as AssistedEvidence,
  AssistedProposalKind,
} from '../velvet/generated';

/** Auto-tag previews are always dry runs; the module sets `dryRun` itself. */
export type AutoTagPreviewInput = Omit<AutoTagPreviewRequest, 'dryRun'>;
export type AssistedTargetKind = AutoTagPreviewRequest['targetKinds'][number];

export const createFilenamePreview = async (
  libraryId: string,
  sceneIds: string[]
): Promise<AssistedPreview> =>
  callVelvetSdk(() =>
    sdkCreateFilenamePreview({ path: { libraryId }, body: { sceneIds }, throwOnError: true })
  );

export const createAutoTagPreview = async (
  libraryId: string,
  input: AutoTagPreviewInput
): Promise<AssistedPreview> =>
  callVelvetSdk(() =>
    sdkCreateAutoTagPreview({
      path: { libraryId },
      body: { ...input, dryRun: true },
      throwOnError: true,
    })
  );

export const getAssistedPreview = async (
  libraryId: string,
  previewId: string,
  signal?: AbortSignal
): Promise<AssistedPreview> =>
  callVelvetSdk(() =>
    sdkGetAssistedPreview({
      path: { libraryId, previewId },
      signal: compatibleVelvetSignal(signal),
      throwOnError: true,
    })
  );

export const applyAssistedPreview = async (
  libraryId: string,
  previewId: string,
  idempotencyKey: string
): Promise<OperationalJob> =>
  callVelvetSdk(() =>
    sdkApplyAssistedPreview({
      path: { libraryId, previewId },
      body: { idempotencyKey },
      throwOnError: true,
    })
  );
