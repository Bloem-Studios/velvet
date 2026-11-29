import {
  exportPortableCatalog,
  importPortableCatalog,
  type PortableCatalogImportResult,
  type PortableCatalogSnapshot,
} from '../velvet/generated';
import { callVelvetSdk, callVelvetSdkWithResponse } from '../velvet/sdkTransport';

export interface CatalogImportReceipt {
  result: PortableCatalogImportResult;
  requestId: string;
}

export const exportCatalog = (libraryId: string): Promise<PortableCatalogSnapshot> =>
  callVelvetSdk(() => exportPortableCatalog({ path: { libraryId }, throwOnError: true }));

export const importCatalog = (
  libraryId: string,
  snapshot: PortableCatalogSnapshot,
  dryRun: boolean,
  sourceRemap: Record<string, string> = {},
  pathRemap: Record<string, string> = {},
  enrichMissingProviderAliases = false
): Promise<CatalogImportReceipt> =>
  callVelvetSdkWithResponse(() =>
    importPortableCatalog({
      path: { libraryId },
      body: { snapshot, dryRun, sourceRemap, pathRemap, enrichMissingProviderAliases },
      throwOnError: true,
    })
  ).then(({ data, response }) => ({
    result: data,
    requestId: response.headers.get('X-Request-ID') ?? '',
  }));
