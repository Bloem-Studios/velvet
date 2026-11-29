# Velvet Plugin Runtime

Velvet loads optional external JavaScript plugins that the deployment mounts into the container.
Plugin code is never bundled into the core image, and the image has no npm to download any. First-party
plugins are WASI packages that run in Velvet Core, not here. Approved plugins may declare a browser bundle that Velvet serves
from the same origin and activates through a versioned host contract.

## Runtime Model

1. The deployment mounts plugin packages under `VELVET_PLUGINS_DIR`.
2. The mount provides `manifest.json`, or the deployment supplies
   `VELVET_PLUGIN_SOURCES_JSON`.
3. `src/server/plugin-runtime.js` validates and imports each server entry.
4. The host activates server contributions and exposes approved browser entries under
   `/api/plugins/{pluginId}/client.js`.
5. `/api/plugins` exposes names, versions, contributed modules, provider selection, and sanitized
   errors. Filesystem paths and credentials are never returned.
6. Before React mounts, the browser imports active client entries and lets them register optional
   capability providers through host API version `1`.

Core capabilities remain available when optional plugins are absent. A plugin-owned capability has
no hidden core substitute.

## Configuration

```env
VELVET_ENABLE_PLUGINS=true
VELVET_PLUGINS_DIR=/plugins
VELVET_PLUGIN_DATA_DIR=/app/data/plugins
VELVET_PLUGIN_SOURCES_JSON={"plugins":{"userData":{"kind":"path","path":"/plugins/user-data-plugin"}}}
```

`VELVET_PLUGIN_SOURCES_JSON` is optional when `${VELVET_PLUGINS_DIR}/manifest.json` exists. Relative
paths in a mounted manifest resolve from `VELVET_PLUGINS_DIR`.

For migration, `VITE_ENABLE_PLUGINS`, `VITE_PLUGIN_SOURCES_JSON`,
`USER_DATA_PLUGIN_MODULE`, and `USER_DATA_PLUGIN_ENABLED` are still accepted server-side. They are
not exposed through `/api/config` and should not be used for new deployments.

## Supported Sources

- `path`: A mounted package directory or an explicit `.js`, `.mjs`, or `.cjs` server entry. Mounted
  directories must remain below `VELVET_PLUGINS_DIR` and expose `./server` in `package.json`.
- `package`: A package already resolvable by Node. Velvet imports its `./server` export.
- `git`: Accepted as source metadata but must be resolved by a deployment-controlled prep step.
  Velvet does not clone repositories or receive repository credentials.

Package and git acquisition belongs outside the application container so registry and deploy-key
credentials never enter Velvet's runtime environment.

### Removed Startup Installer

Startup no longer downloads plugins. `VELVET_PLUGIN_CATALOGS_JSON`, `VELVET_PLUGIN_IDS`,
`PLUGIN_RELEASE_ASSETS`, `PLUGIN_PACKAGES`, and `HOMELAB_PLUGIN_PACKAGES` now stop the server with an
error naming them, so a deployment that still sets them does not start without its plugins. Fetch
and verify a package before the container starts, mount it, and list it as a `path` source.

## User Data Plugin

The User Data capability exports `registerUserDataRoutes` and `userDataClientEntry`. Velvet gives
the server half generic HTTP/auth/cache adapters and a data directory under
`${VELVET_PLUGIN_DATA_DIR}/{pluginId}`. The browser half registers a `UserDataManager` provider.
The plugin owns persistence, migration, playback-progress, playlist, favorite, settings, and
recommendation-sync behavior; Velvet neither defines those routes nor supplies a persistence
fallback.

Browser-local history and recommendation inputs remain core behavior. The optional plugin can add
synchronized account data without becoming a prerequisite for local recommendations.

## Availability

`GET /api/plugins` returns a sanitized manifest:

```json
{
  "enabled": true,
  "state": "active",
  "plugins": [
    {
      "id": "userData",
      "name": "@velvet-project/velvet-user-data",
      "version": "0.1.4",
      "status": "active",
      "modules": ["user-data"]
    }
  ],
  "modules": {
    "userData": {
      "status": "active",
      "provider": "plugin",
      "pluginId": "userData",
      "clientEntry": "/api/plugins/userData/client.js"
    }
  }
}
```

Settings displays this same contract. A failed plugin is reported as `degraded` with a stable error
code and generic message; raw exception text, paths, and secrets stay server-side.

## Docker

- `docker-compose.plugins.example.yml` demonstrates a local mounted checkout.

Restart Velvet after changing the mounted plugins.
