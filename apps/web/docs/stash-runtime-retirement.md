# Stash runtime retirement

Normal Velvet operation needs no Stash process, URL, API key, GraphQL gateway or media proxy.

The normal server fails closed for `/media/*` and does not read `STASH_API_URL` or `STASH_API_KEY`.

## Optional migration bridge

The bounded bridge documented in [stash-migration-bridge.md](./stash-migration-bridge.md) is the only retained Stash-shaped public surface. It is disabled by default, uses a fixed allowlist, calls Velvet APIs only, rejects query-string credentials, and exists solely to migrate supported clients while they adopt Velvet's generated SDK.
