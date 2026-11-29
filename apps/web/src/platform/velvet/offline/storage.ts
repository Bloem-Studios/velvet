/** Small versioned documents plus independent immutable payloads. Compare/replace,
 * payload publication and removal are one transaction. Collection names are SDK-owned.
 */
export type OfflineRecord = { revision: number; data: Uint8Array | null };
export interface OfflineDocumentStorage {
  read(scope: string, collection: string): Promise<OfflineRecord>;
  replace(
    scope: string,
    collection: string,
    revision: number,
    data: Uint8Array,
    payloads: ReadonlyMap<string, Uint8Array>,
    livePayloads: ReadonlySet<string>
  ): Promise<boolean>;
  payload(scope: string, collection: string, id: string): Promise<Uint8Array | null>;
}
