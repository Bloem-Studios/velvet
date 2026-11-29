# Optional Velvet user-data extension

This is the first-party reference implementation of the `v1` extension contract for synchronized
user state. It is source code for a separately built and signed package. Velvet does not bundle,
install, activate, or migrate it by default, and Core never creates a fallback personalization
store.

The package requests only `tasks:run` for its extension-owned timestamp migration and
`user-data:store` for the authenticated user's `state` resource. Velvet supplies a stable
extension-scoped pseudonym and the `user` or `admin` role; raw OIDC subjects, claims, emails, tokens,
and another user's state never enter the package.

## State contract

Clients store one bounded JSON document per pseudonymous actor. The current document can contain:

- canonical scene IDs for favorites, history, resume, exclusions, and recommendation inputs;
- first-class playlists with stable IDs and ordered `items` arrays;
- preferences and versioned saved-view definitions; and
- client-owned timestamps or progress values needed to merge offline state.

The package preserves the document exactly and uses an optimistic `revision` for concurrent writes.
Clients hydrate canonical scene summaries through the Velvet Server SDK; the extension neither
copies catalog metadata nor receives filesystem paths.

`GET state` reads the current actor's document. `PUT state` accepts these operations:

- `replace` with `expectedRevision` and `state`;
- `usage`, `export`, or `erase` for the current actor;
- `migration_dry_run` with alias-resolution results classified as resolvable, ambiguous, orphaned,
  or conflicting;
- `migration_import` with a dry-run digest, idempotency key, expected revision, and the complete
  canonical state document produced by the client (including ordered playlists);
- `migration_rollback` while the cutover backup exists; and
- `migration_accept` to delete that backup and finalize cutover.

A Stash migration client resolves old identifiers through the versioned
`GET /api/v1/scenes/resolve?namespace=...&externalId=...` command before submitting the bounded
dry-run. The plugin never reads Stash SQLite, contacts Stash, or stores legacy IDs in active user
state.

Disable stops all reads and writes immediately while retaining the namespace. The standard
extension lifecycle supplies full owned-data export plus explicit uninstall-retain or
uninstall-delete behavior.
