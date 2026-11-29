import {
  cancelOperationalJob as sdkCancelOperationalJob,
  getOperationalJob as sdkGetOperationalJob,
  listOperationalJobEvents as sdkListOperationalJobEvents,
  listOperationalJobs as sdkListOperationalJobs,
  startSyntheticMediaJob as sdkStartSyntheticMediaJob,
  type OperationalJob,
  type OperationalJobEventList,
  type OperationalJobList,
  type OperationalJobStatus,
  type OperationalJobType,
} from '../velvet/generated';
import { callVelvetSdk, compatibleVelvetSignal } from '../velvet/sdkTransport';

export type {
  OperationalJob,
  OperationalJobError,
  OperationalJobEvent,
  OperationalJobEventList as OperationalJobEventPage,
  OperationalJobList as OperationalJobPage,
  OperationalJobProgress,
  OperationalJobStatus,
  OperationalJobSubtask,
  OperationalJobType,
} from '../velvet/generated';

export const startSyntheticMediaJob = async (
  libraryId: string,
  idempotencyKey: string,
  parentJobId = ''
): Promise<OperationalJob> =>
  callVelvetSdk(() =>
    sdkStartSyntheticMediaJob({
      path: { libraryId },
      body: { idempotencyKey, ...(parentJobId ? { parentJobId } : {}) },
      throwOnError: true,
    })
  );

export const listOperationalJobs = async (
  libraryId: string,
  status: OperationalJobStatus | '',
  type: OperationalJobType | '',
  cursor: string | null,
  signal?: AbortSignal
): Promise<OperationalJobList> =>
  callVelvetSdk(() =>
    sdkListOperationalJobs({
      path: { libraryId },
      query: {
        limit: 20,
        ...(status ? { status } : {}),
        ...(type ? { type } : {}),
        ...(cursor ? { cursor } : {}),
      },
      signal: compatibleVelvetSignal(signal),
      throwOnError: true,
    })
  );

export const getOperationalJob = async (
  libraryId: string,
  jobId: string,
  signal?: AbortSignal
): Promise<OperationalJob> =>
  callVelvetSdk(() =>
    sdkGetOperationalJob({
      path: { libraryId, jobId },
      signal: compatibleVelvetSignal(signal),
      throwOnError: true,
    })
  );

export const cancelOperationalJob = async (
  libraryId: string,
  jobId: string
): Promise<OperationalJob> =>
  callVelvetSdk(() => sdkCancelOperationalJob({ path: { libraryId, jobId }, throwOnError: true }));

export const listOperationalJobEvents = async (
  libraryId: string,
  jobId: string,
  after: number,
  signal?: AbortSignal
): Promise<OperationalJobEventList> =>
  callVelvetSdk(() =>
    sdkListOperationalJobEvents({
      path: { libraryId, jobId },
      query: { after, limit: 100 },
      signal: compatibleVelvetSignal(signal),
      throwOnError: true,
    })
  );
