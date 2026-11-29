// Media player credentials are not gateway storage: Velvet Server keeps and verifies them
// (core-device-credentials.js).
const isAvailableStore = (store) => Boolean(store?.isConnected);

const noopKeyValueStore = {
  get: async () => null,
  set: async () => undefined,
  del: async () => undefined,
  touch: async () => undefined,
  keys: async () => [],
  flushPattern: async () => 0,
};

const noopUserDataStore = {
  getUserData: async () => null,
  setUserData: async () => false,
  getAllUserData: () => ({}),
  getPlaylists: () => [],
  getPlaylist: () => null,
  createPlaylist: () => null,
  updatePlaylist: () => false,
  deletePlaylist: () => false,
  addPlaylistItem: () => null,
  removePlaylistItem: () => false,
  reorderPlaylistItems: () => false,
  getPlaylistFirstScene: () => null,
  getStreamyfinConfig: () => null,
  setStreamyfinConfig: () => false,
};

const noopPlaybackStore = {
  getPlaybackProgress: () => null,
  getAllPlaybackProgress: () => new Map(),
  getContinueWatching: () => [],
  updatePlaybackProgress: () => false,
  clearUserPlaybackProgress: () => 0,
};

const noopCleanupStore = {
  cleanupOldPlaybackProgress: () => ({ deleted: 0, remaining: 0 }),
};

const NOOP_ROLES = Object.freeze({
  keyValueStore: noopKeyValueStore,
  userDataStore: noopUserDataStore,
  playbackStore: noopPlaybackStore,
  cleanupStore: noopCleanupStore,
});

export const STORAGE_ROLES = Object.freeze(Object.keys(NOOP_ROLES));

const resolveRoles = ({ store = null, ...roles } = {}) => {
  const persistentStore = isAvailableStore(store) ? store : null;
  return Object.fromEntries(
    STORAGE_ROLES.map((role) => [role, roles[role] || persistentStore || NOOP_ROLES[role]])
  );
};

export function createServerStorageBoundary(options = {}) {
  const resolved = resolveRoles(options);
  return {
    hasPersistentStore: resolved.keyValueStore !== noopKeyValueStore,
    unavailableRoles: STORAGE_ROLES.filter((role) => resolved[role] === NOOP_ROLES[role]),
    ...resolved,
  };
}

// Each role is a stable facade: modules may destructure `serverStorage` at import time and
// still reach the implementation selected later by `configureServerStorage` during startup.
const createRoleFacade = (getTarget) =>
  new Proxy(
    {},
    {
      get(_facade, property) {
        const target = getTarget();
        const value = target[property];
        return typeof value === 'function' ? value.bind(target) : value;
      },
      has(_facade, property) {
        return property in getTarget();
      },
    }
  );

function createConfigurableServerStorage() {
  let current = createServerStorageBoundary();
  const storage = {
    get hasPersistentStore() {
      return current.hasPersistentStore;
    },
    get unavailableRoles() {
      return [...current.unavailableRoles];
    },
  };
  for (const role of STORAGE_ROLES) {
    storage[role] = createRoleFacade(() => current[role]);
  }
  storage.configure = (options = {}) => {
    current = createServerStorageBoundary(options);
    return storage;
  };
  return storage;
}

export const serverStorage = createConfigurableServerStorage();

export const configureServerStorage = (options) => serverStorage.configure(options);
