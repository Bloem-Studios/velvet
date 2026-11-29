# Bounded Stash API migration bridge

The optional `/api/graphql` migration endpoint is disabled by default. When enabled, it accepts
an authenticated browser session or device credential and maps only the following named operations
to Velvet API v1 commands. It is not part of readiness and never forwards GraphQL to Stash.

| Operation        | Kind     | Root field       | Velvet command                                                 |
| ---------------- | -------- | ---------------- | -------------------------------------------------------------- |
| `Version`        | query    | `version`        | static bridge capability fixture                               |
| `FindScene`      | query    | `findScene`      | canonical scene graph and, only when selected, a playback plan |
| `FindScenes`     | query    | `findScenes`     | bounded canonical scene browse                                 |
| `FindPerformers` | query    | `findPerformers` | bounded performer browse                                       |
| `FindStudios`    | query    | `findStudios`    | bounded studio browse                                          |
| `FindTags`       | query    | `findTags`       | bounded tag browse                                             |
| `JobQueue`       | query    | `jobQueue`       | bounded operational job page                                   |
| `FindJob`        | query    | `findJob`        | one operational job                                            |
| `StopJob`        | mutation | `stopJob`        | acknowledged operational-job cancellation                      |

The schema in `src/server/stash-migration-api-bridge.js` is the field allowlist and its tests are
the pinned fixture. Page sizes are capped at 100 and job pages at 20. Returned artwork, preview,
sprite, VTT, and HLS URLs come from Velvet responses.

Authenticated browser readers and device callers can poll ordinary jobs with `JobQueue` and
`FindJob`. Extension tasks (`type: extension_task`) are excluded from their queue responses;
looking up a known extension-task ID produces the same public result as an absent job ID:
`data.findJob: null` and an `UNSUPPORTED_STASH_OPERATION` error with message
`Velvet migration command failed (404)` (HTTP 400 from the GraphQL route). Only canonical
administrators receive extension-task fields or use `StopJob`. Administrator authority comes
from the caller's trusted `roles` or `realm_access.roles` containing trimmed, case-sensitive
`admin`, including those claims in the browser's UserInfo profile. The bridge returns only
`id`, `status`, `description` (or job type), numeric `progress`, and `error` message; arguments,
results, and resource readings are outside its schema.

Job visibility is enforced at the Web response boundary. The current adapter has one configured
`VELVET_STASH_BRIDGE_TOKEN` and fetches Core records with that credential before filtering.
There is no separate reader-token configuration; Core also refuses ordinary job reads to
nonadministrative device principals. Consequently, an administrator-capable service bearer
still retrieves extension tasks inside Web for reader/device requests. This repair does not
remove that internal elevated fetch. Filtering can shorten the first 20-job page; it does not
fetch later pages to replace hidden tasks. No total or cursor is exposed by the bridge.

The same service bearer handles `FindScene` when `paths.stream` is selected, posting fixed
capabilities to `/api/v1/scenes/:id/playback-plans`. Playback planning needs catalog-read
authority, not administrator authority. Core evaluates visibility, client policy (including
role/subject/device rules), and playback-session ownership using the service principal, not
the requesting browser/device. This is appropriate only for a migration deployment where
that service identity's catalog and playback policy are intended for all bridge callers;
it does not preserve individual caller policies or create caller-owned sessions. Administrator
authority needed for job cancellation is excess authority for playback planning. Caller-bound
playback credentials/session delivery remain a separate design follow-up; no playback behavior
is changed by the job filter.

Anonymous/multiple operations, fragments, subscriptions, introspection, unknown fields or
mutations, raw SQL, internal migrations, filesystem paths, and unrestricted forwarding return
`UNSUPPORTED_STASH_OPERATION`. Query-string API keys are rejected; use a scoped credential in the
authorization header. Keep the dedicated server credential restricted to the authority needed
for this optional bridge. Core currently requires administrator authority for job cancellation;
the bridge enforces the caller's canonical administrator claim before dispatching it.
