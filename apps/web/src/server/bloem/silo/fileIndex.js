// Bloem: Silo file ids for Velvet renditions, with the scene each rendition belongs to. Silo's apps play a
// `file_id` (a decimal string, ids.js kind 'file'), but Core plays and serves a rendition only under its scene
// (`/api/v1/scenes/{sceneId}/renditions/{renditionId}/media`, `/scenes/{sceneId}/playback-plans`) and has no
// rendition → scene lookup. So whoever hands a file id to an app (catalog versions, watch detail, episode files)
// takes it from `fileIdFor`, which also records the rendition's scene and library; playback start resolves it
// back with `resolve`. Both directions live in Valkey without expiry, like the id map itself.
//
// `createFileIndex({ store, ids })` → `{ fileIdFor({ renditionId, sceneId, libraryId }), resolve(fileId) }`.
// Stateless: any number of instances over the same store agree.

const UUID = /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/i;
const NO_EXPIRY = 0;

const lower = (value) => (typeof value === 'string' ? value.trim().toLowerCase() : '');

export function createFileIndex({ store, ids, prefix = 'bloem:silo:file-scene:' }) {
  const sceneKey = (renditionId) => `${prefix}${renditionId}`;

  /** The decimal file id for a rendition; remembers its scene (and library) the first time, or when it moved. */
  async function fileIdFor({ renditionId, sceneId, libraryId } = {}) {
    const rendition = lower(renditionId);
    const scene = lower(sceneId);
    if (!UUID.test(rendition) || !UUID.test(scene))
      throw new TypeError('fileIdFor needs rendition and scene uuids');
    const library = UUID.test(lower(libraryId)) ? lower(libraryId) : '';
    const fileId = await ids.toDecimal('file', rendition);
    const known = await store.get(sceneKey(rendition));
    if (known?.sceneId !== scene || (library && known?.libraryId !== library)) {
      await store.set(
        sceneKey(rendition),
        { sceneId: scene, libraryId: library || known?.libraryId || '' },
        NO_EXPIRY
      );
    }
    return fileId;
  }

  /**
   * `{ fileId, renditionId, sceneId, libraryId }` for a decimal file id; `sceneId` (and `libraryId`) are '' when the
   * file id was minted without fileIdFor. Null for an unknown or malformed id.
   */
  async function resolve(fileId) {
    const renditionId = await ids.fromDecimal(
      'file',
      typeof fileId === 'string' ? fileId : String(fileId ?? '')
    );
    if (!renditionId) return null;
    const known = await store.get(sceneKey(renditionId));
    return {
      fileId: String(fileId),
      renditionId,
      sceneId: UUID.test(lower(known?.sceneId)) ? lower(known.sceneId) : '',
      libraryId: UUID.test(lower(known?.libraryId)) ? lower(known.libraryId) : '',
    };
  }

  return { fileIdFor, resolve };
}
