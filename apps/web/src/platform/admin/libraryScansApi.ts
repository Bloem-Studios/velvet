import {
  cancelLibraryScan as sdkCancelLibraryScan,
  getLibraryScan as sdkGetLibraryScan,
  listLibraryScans as sdkListLibraryScans,
  startLibraryScan as sdkStartLibraryScan,
  type ScanJob,
  type ScanJobStatus,
} from '../velvet/generated';
import { callVelvetSdk, compatibleVelvetSignal } from '../velvet/sdkTransport';

export type { ScanJob, ScanJobStatus, ScanPhase, ScanSourceError } from '../velvet/generated';

export const isActiveLibraryScan = (job: { status: ScanJobStatus }): boolean =>
  job.status === 'queued' || job.status === 'running' || job.status === 'cancelling';

export const listLibraryScans = async (
  libraryId: string,
  signal?: AbortSignal
): Promise<ScanJob[]> =>
  (
    await callVelvetSdk(() =>
      sdkListLibraryScans({
        path: { libraryId },
        signal: compatibleVelvetSignal(signal),
        throwOnError: true,
      })
    )
  ).items;

export const startLibraryScan = async (libraryId: string, sourceId?: string): Promise<ScanJob> =>
  callVelvetSdk(() =>
    sdkStartLibraryScan({
      path: { libraryId },
      ...(sourceId !== undefined ? { body: { sourceId } } : {}),
      throwOnError: true,
    })
  );

export const getLibraryScan = async (
  libraryId: string,
  scanId: string,
  signal?: AbortSignal
): Promise<ScanJob> =>
  callVelvetSdk(() =>
    sdkGetLibraryScan({
      path: { libraryId, scanId },
      signal: compatibleVelvetSignal(signal),
      throwOnError: true,
    })
  );

export const cancelLibraryScan = async (libraryId: string, scanId: string): Promise<ScanJob> =>
  callVelvetSdk(() => sdkCancelLibraryScan({ path: { libraryId, scanId }, throwOnError: true }));
