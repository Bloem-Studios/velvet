import jellyfinRoutes, {
  configureJellyfinIdentity,
  configureJellyfinUpstream,
  configureJellyfinUserData,
  configureJellyfinOperationalStore,
  getConnectedClients,
  getConnectionStats,
} from '../../../modules/jellyfin/server/jellyfin-routes.js';

export const jellyfinBundledPlugin = {
  id: 'jellyfin',
  kind: 'protocol-compatibility',
  modules: ['catalog', 'media-delivery', 'playback'],
};

export const loadJellyfinBundledPlugin = () => ({
  ...jellyfinBundledPlugin,
  router: jellyfinRoutes,
  configureUpstream: configureJellyfinUpstream,
  configureIdentity: configureJellyfinIdentity,
  configureUserData: configureJellyfinUserData,
  configureOperationalStore: configureJellyfinOperationalStore,
  getConnectedClients,
  getConnectionStats,
});
