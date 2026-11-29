import {
  applyStashConnection as sdkApplyStashConnection,
  applyStashImport as sdkApplyStashImport,
  planStashConnection as sdkPlanStashConnection,
  planStashImport as sdkPlanStashImport,
  testStashConnection as sdkTestStashConnection,
  type PortableCatalogImportResult,
  type StashConnectionPlanRequestWritable,
  type StashConnectionApplyRequestWritable,
  type StashConnectionPreview,
  type StashConnectionRequestWritable,
  type StashConnectionResult,
  type StashImportPlan,
  type StashImportRequest,
} from '../velvet/generated';
import { callVelvetSdk } from '../velvet/sdkTransport';

export const planStashImport = (
  libraryId: string,
  request: StashImportRequest
): Promise<StashImportPlan> =>
  callVelvetSdk(() =>
    sdkPlanStashImport({ path: { libraryId }, body: request, throwOnError: true })
  );

export const applyStashImport = (
  libraryId: string,
  request: StashImportRequest
): Promise<PortableCatalogImportResult> =>
  callVelvetSdk(() =>
    sdkApplyStashImport({ path: { libraryId }, body: request, throwOnError: true })
  );

export const testStashConnection = (
  libraryId: string,
  request: StashConnectionRequestWritable
): Promise<StashConnectionResult> =>
  callVelvetSdk(() =>
    sdkTestStashConnection({ path: { libraryId }, body: request, throwOnError: true })
  );

export const planStashConnection = (
  libraryId: string,
  request: StashConnectionPlanRequestWritable
): Promise<StashConnectionPreview> =>
  callVelvetSdk(() =>
    sdkPlanStashConnection({ path: { libraryId }, body: request, throwOnError: true })
  );

export const applyStashConnection = (
  libraryId: string,
  request: StashConnectionApplyRequestWritable
): Promise<PortableCatalogImportResult> =>
  callVelvetSdk(() =>
    sdkApplyStashConnection({ path: { libraryId }, body: request, throwOnError: true })
  );
