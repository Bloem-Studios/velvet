# Velvet Web

The Web client and gateway for Velvet. Velvet Server is the authoritative catalog, policy, media,
and playback service; Stash access is retained only behind explicit migration and compatibility
boundaries.

---

## Key Features

### **Secure Authentication**

- **OIDC/SSO Integration** - Use OIDC or OAUTH2 compatible provider
- **Private user data** — viewing history, favorites, progress, and recommendations stay in the browser unless Velvet Server reports the optional `app.velvet.user-data` plugin, which then stores them on the server

### **Performance Optimized**

- **Container release conformance** through the monorepo GitHub Actions workflows
- **Intelligent Caching** with Valkey (Redis-compatible) backend
- **Smart Recommendations** using content similarity algorithms

### **Content Discovery**

- **Advanced Search** across scenes, performers, studios, and tags
- **Fuzzy Search** with instant results
- **Personalized Recommendations** based on viewing history
- **VTT Video Thumbnails** with hover scrubbing

### **Production Ready**

- **GitHub Actions CI/CD** with Server, Web, SDK, and container checks
- **Health Monitoring** with the `/healthz` endpoint
- **Professional SFW Mode** (`/sfw` route) for workplace usage
- **Module-friendly runtime** via `src/modules/*` and `src/plugins/*` bootstrap points

---

## Quick Start

### The compose stack (recommended)

Web runs together with Velvet Server, PostgreSQL and Valkey from the published images; the root
`README.md` has the full quick start.

```bash
git clone https://github.com/Velvet-Project/velvet.git
cd velvet
scripts/generate-secrets.sh
# Edit deploy/compose/.env: media and data paths, VELVET_PUBLIC_URL, the OIDC client, and how your
# proxy reaches Web (Web publishes no host port):
#   COMPOSE_FILE=compose.yaml:compose.proxy.yaml     plus VELVET_PROXY_NETWORK (proxy in Docker)
#   COMPOSE_FILE=compose.yaml:compose.loopback.yaml  nginx on the host, 127.0.0.1:13000
cd deploy/compose
./preflight.sh
docker compose pull
docker compose up -d --wait
```

Behind a proxy, set `VELVET_WEB_BEHIND_PROXY=true`; every peer that can reach Web's port is then
trusted as the proxy. See `deploy/compose/README.md`, "Client addresses behind a proxy or CDN".

When the proxy reaches Web over a network other containers share, authenticate the hop instead:
generate a value (`openssl rand -hex 32`), mount it as a file and set
`VELVET_WEB_PROXY_SECRET_FILE` to its path, and make the proxy set `X-Velvet-Proxy-Secret` (or
`VELVET_WEB_PROXY_SECRET_HEADER`) to it on every request, overwriting any client value. Web then
believes forwarded headers only on requests carrying that value, serves every other request as
from its direct peer, and strips the header before logging or forwarding anything. See
`deploy/compose/README.md`, "Authenticate the proxy hop", for the precedence with the other settings and
Traefik, Caddy and nginx examples.

### Web-only development

```bash
cd apps/web
npm install
npm run dev
```

### Legacy compatibility Compose (optional)

The app-local Compose files are retained only for migration and compatibility development. Run
them from `apps/web`, never from the monorepo root:

```bash
cd apps/web
docker compose -f docker-compose.yml -f docker-compose.plugins.example.yml up
```

The example compose includes:

- Live mount path in `VELVET_PLUGINS_DIR`
- `VELVET_ENABLE_PLUGINS` server flag

The server validates mounted plugins at startup, activates supported contributions, and falls back
to built-in modules if a plugin is unavailable. Plugin status is visible in Settings.

### Manual Docker

Run Web with the compose stack in [`deploy/compose`](../../deploy/compose/README.md), which
starts it with Velvet Server, PostgreSQL and Valkey. Web needs Valkey for authenticated sessions.

---

## Configuration

### Required Environment Variables

```env
# Core Configuration
VITE_APP_NAME=Your-Portal-Name
VITE_OIDC_AUTHORITY=https://your-oidc-provider.com
VITE_OIDC_CLIENT_ID=velvet

# Backend Configuration (server-side only)
VELVET_SERVER_URL=http://velvet-server:8080
REDIS_URL=redis://localhost:6379
VELVET_API_CACHE_TTL_SECONDS=15
USER_DATA_ENCRYPTION_KEY=your-base64-32-byte-secret
# Session cookie signing secret (>= 32 chars; generate with `openssl rand -hex 32`).
# Required when authentication is enabled; the server refuses to start without it.
SESSION_SECRET=output-of-openssl-rand-hex-32
```

### Optional Features

```env
# Disable authentication for development
VITE_DISABLE_AUTH=true

# Server-side plugins
VELVET_ENABLE_PLUGINS=false
VELVET_PLUGINS_DIR=
VELVET_PLUGIN_DATA_DIR=/app/data/plugins

# Auto-redirect to OIDC login
VITE_OIDC_AUTO_REDIRECT=false
```

### OIDC Provider Setup

Configure your OIDC provider with:

- **Redirect URI**: `https://your-domain/auth/callback` (exactly `PUBLIC_URL` followed by `/auth/callback`)
- **Post Logout Redirect URI**: `https://your-domain`
- **Grant Type**: Authorization Code
- **Scopes**: openid, profile, email, and `groups` and `offline_access` where the provider supports them
- **Roles**: `admin` or `user` in a `roles` claim, in both the access token and UserInfo

Per-provider guides (Authentik, Pocket ID, Authelia, Keycloak, Kanidm): [`docs/oidc-providers.md`](docs/oidc-providers.md).

---

My Collection (favorites and lists) is available when Velvet Core reports an available user-data provider. It does not require a feature flag or personalized recommendations. Existing browser-stored collections remain available with local personalization. Turning recommendations off preserves saved items; Clear user data explicitly removes them.

## Architecture

### Tech Stack

- **Frontend**: React 19 + TypeScript + Tailwind CSS
- **Backend**: Express.js gateway to the Velvet Server REST API + Valkey
- **Data Fetching**: TanStack Query + the generated Velvet Server SDK
- **Authentication**: OIDC/OAuth 2.0 integration
- **Deployment**: Docker + monorepo GitHub Actions

### Key Components

- **Media Proxy**: Secure content delivery with caching
- **TanStack Query**: server state, infinite queries, and request caching over the REST API
- **Recommendation Engine**: Content similarity algorithms
- **SFW Mode**: Professional workplace-friendly interface

### Modular Runtime

- **Modules**: domain features are split across `src/modules/*` with a shared registry.
- **User-data module factory**: `bootstrapUserDataModule()` supports custom factories via:
  - `factory` (direct injected implementation)
  - `loadFactory` (async plugin-backed factory resolution)
  - `enabled: false` fallback to no-op persistence when desired.
- **Plugin runtime**: the server loads validated mounted/package contributions and exposes a
  sanitized `/api/plugins` availability manifest.
- **Failure behavior**: missing or failed plugins fall back to built-in providers without blocking
  application startup.
- **Browser boundary**: frontend code uses stable core adapters and never imports arbitrary mounted
  plugin code.

### Product Rules

- **Primary use loop**: browse, play, keep browsing, restore without losing place.
- **Playback trust**: no surprise restarts, lost timestamps, accidental docking, or unsupported controls.
- **Browse memory**: browser back should restore scroll, filters, and context for daily library use.
- **Mini-player contract**: preserve timecode and playing state while browsing, with clear close, drag, resize, and restore behavior.

---

## Development

### Local Development

```bash
npm install
npm run dev
```

### Environment

Create a `.env` from `.env.example` and set at minimum:

```
VELVET_SERVER_URL=http://127.0.0.1:8080
VITE_DISABLE_AUTH=true
```

When authentication is enabled, also set:

```
USER_DATA_ENCRYPTION_KEY=your-base64-32-byte-secret
SESSION_SECRET=output-of-openssl-rand-hex-32
```

Existing Stash deployments can opt into the temporary migration bridge with
`VELVET_STASH_MIGRATION_BRIDGE_ENABLED=true` plus a dedicated, scoped
`VELVET_STASH_BRIDGE_TOKEN`. The bridge maps its pinned GraphQL subset to Velvet and never
contacts a Stash runtime. See [the migration bridge contract](docs/stash-migration-bridge.md).

### Build for Production

```bash
npm run build
npm run preview
```

### Docker Development

```bash
# Build with versioning
./scripts/docker-build.sh

# Validate CI setup
./scripts/validate-ci.sh

# Generate version
node scripts/generate-version.js
```

---

## CI/CD

The root monorepo workflows provide:

- Server and Web tests and builds
- Generated SDK drift checks
- Security scanning with Trivy
- Versioned release container conformance

See the root `.github/workflows/` directory. Publishing remains an explicit release action.

---

## Features

### Content Management

- Browse scenes, performers, studios, galleries
- Advanced filtering and search
- Favorites management with user-specific storage
- Viewing history and recommendations

### Video Experience

- Vidstack player with VTT thumbnail scrubbing
- Native HTML5 fallback option
- Theater mode for immersive viewing
- Keyboard shortcuts and controls

### Professional Mode

- SFW interface at `/sfw` route
- Email-style content display
- Workplace-appropriate navigation
- Professional aesthetic

---

## Security

### Data Protection

- No plaintext credentials stored
- User data (history, favorites, etc.) stays in the browser unless the optional `app.velvet.user-data` plugin stores it on Velvet Server.
- Secure media proxy preventing direct access
- CORS and security headers configured

### Compliance Ready

- OIDC/OAuth 2.0 standard authentication
- Audit logging capabilities
- Secure session management
- Content access controls

---

## License

The Web app and gateway are licensed under the GNU Affero General Public License, version 3 only
(`AGPL-3.0-only`); see [`LICENSE`](LICENSE). The repository-wide licensing model, including
the Apache-2.0 SDKs and third-party components, is described in [`../../LICENSING.md`](../../LICENSING.md).

---

## Support

- **Issues**: GitHub issues on the repository; see the root [`CONTRIBUTING.md`](../../CONTRIBUTING.md)
- **Security**: [`SECURITY.md`](../../SECURITY.md)
- **CI/CD**: See the root `.github/workflows/` directory

---

_Built with enterprise-grade security and performance in mind._
