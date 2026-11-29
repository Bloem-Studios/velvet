# Stash runtime retirement

Velvet's normal production runtime no longer requires a Stash process, Stash URL, API key, GraphQL gateway, or media proxy.

## Replacement trace

| Retired runtime seam                                          | Velvet replacement                                                                                     |
| ------------------------------------------------------------- | ------------------------------------------------------------------------------------------------------ |
| Generic Stash GraphQL forwarding                              | Versioned Velvet REST operations and generated SDK clients                                             |
| Stash scene, performer, studio, tag, image, and gallery reads | Canonical library catalog and discovery APIs                                                           |
| Stash media and filesystem-path proxying                      | Owner-authorized opaque playback sessions, HLS manifests, generated artwork, and generated seek assets |
| Stash search routes                                           | Velvet catalog discovery                                                                               |
| Stash job reads and cancellation                              | Velvet operational jobs API                                                                            |
| Stash-backed DeoVR routes                                     | Velvet DeoVR catalog and playback adapters                                                             |
| Stash boot-time cache warmup                                  | Normal bounded Velvet queries and durable jobs                                                         |

The normal server fails closed for `/media/*` and does not read `STASH_API_URL` or `STASH_API_KEY`.

## Optional migration bridge

The bounded bridge documented in [stash-migration-bridge.md](./stash-migration-bridge.md) is the only retained Stash-shaped public surface. It is disabled by default, uses a fixed allowlist, calls Velvet APIs only, rejects query-string credentials, and exists solely to migrate supported clients while they adopt Velvet's generated SDK.

Historical research and design documents may describe the retired implementation. They are not runtime contracts.
