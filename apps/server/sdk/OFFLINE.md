# Offline SDK runtime

Canonical handwritten support lives in `sdk/native/swift`, `sdk/native/kotlin`, and
`sdk/typescript/src/offline`. The native generator and each client repository's normal SDK
sync/drift tool copy these sources alongside generated public transport. Do not patch consumer
generated files. The runtime is under active consumer integration; having these modules does
not imply that every app has a Downloads screen or offline player yet.

## Retained account owner

Construct one `OfflineAccountSession` per storage and scope (a second one, or a second download
manager, throws `alreadyOpen` until the first is retired; file storage is identified by its
directory's real path, so aliases of one directory count as the same storage) with `OfflineScope`, shared `OfflineDocumentStorage`,
device byte/count limits and the signed-in account's `accountId` (the policy's `accountId`, learned
over this sign-in's authenticated connection). In Swift the initializer is `async`: it restores the
account binding from storage before returning. Without an `accountId` and without a binding left by
an earlier session, the session is unbound and refuses every policy until `downloads.pinContext`
pins the authenticated offline context. Keep the account scope stable across token refresh and process
restart within a sign-in, and use a new sign-in generation after retirement. Server URL,
environment, account generation and library/resource identity are independent scope dimensions.
Store no credentials in this namespace.

The session exposes `cache`, `sync`, and `downloads`. Call `retire` before retiring credentials
or presenting another account. It invalidates known players and pending publication in memory
before cleanup begins. `close` attempts every child's protected cleanup even if another child
fails. Keep the retired owner and retry failed cleanup; do not reopen its scope. Platforms must
also persist their cleanup-recovery bookkeeping if it needs to survive a process exit.

`FileOfflineStorage` supplies native private-file storage, atomic replacement and inter-owner
coordination; Swift uses complete file protection. The browser uses `IndexedDBOfflineStorage`.
`OfflineDocumentCacheStorage` projects the cache onto that same document/blob store. A platform
background transfer may supply its own transport but must honor cancellation and the storage
compare-and-replace contract.

## Cached reads

`cache.put/get` take the current effective policy, time and library key. Cached policy is never
fresh authorization. Freshness is bounded by both the original requested TTL and the current
policy TTL; retained stale results are explicitly marked and require `allowStale`. Byte/count
limits and LRU eviction apply. Gallery/artwork kinds additionally enforce their permissions.
A library denial prunes that library's affected entries, not another library's entries.

Supply `isCurrent` for asynchronous account/policy owners. It is checked around storage and
publication so a held request cannot fill a cache after its originating authority changed.
Account close leaves a durable retired marker; another owner cannot resurrect the same scope.

## Account synchronization

Use only when the current server explicitly reports available server storage and
`userData.syncAvailable`. Device/browser-only collections stay in their existing home. Enabling
server storage or signing in is not an import action.

1. `sync.refresh(target, readTransport, currentAuthority)` obtains and durably retains the
   canonical resource and opaque revision through the generated account-sync read endpoint.
2. `sync.enqueue(target, value, observedRevision: null/nil, authority, now)` uses that
   retained revision after restart. An unobserved resource cannot be edited safely offline.
   Null is intentional deletion. Resume is an absolute position, including reset/seek-back.
   History uses the existing bounded `ViewingHistoryInput` play increment, applied once per
   immutable operation identity rather than once per HTTP retry.
3. `sync.flush(applyTransport, currentAuthority)` sends ordered immutable operation identities
   through the generated apply endpoint. Unknown outcomes retry the same identity; the provider
   commits its receipt atomically with the mutation. Do not issue a second legacy write.
4. Show `pending` states and expose `retry`, `discard`, and explicit conflict resolution.
   `keepLocal` creates a new intent against the conflict revision; `useServer` accepts the
   canonical remote value. Neither choice silently uploads unrelated device data.

A snapshot's `valueKnown`, `hasLocalIntent`, `hasPendingIntent` and `needsRefresh` are
meaningful. An applied receipt supplies a revision but no canonical server timestamps, so after an
applied write the written value stays as `localValue` (with `hasLocalIntent` true and
`hasPendingIntent` false) until the target is read again. Never display an unknown value as absence
or let a superseded passive read overwrite a newer edit. Resource observations and pending intent
are stored in one bounded journal; current storage/policy authority still applies to local reads and
recovery controls. Operations expire after seven days and stay as detached `expired` records.
`docs/sdk.md` ("Native offline helpers") gives the coalescing, cap and conflict-resolution rules.

The platform owns request authentication, useful presentation and wake/connectivity scheduling.
Pass the actual current authority closure; do not capture a policy forever. `flush` checks it again
before every send. Cancel the actual HTTP request when the SDK cancellation signal fires (the
generated-client adapters do) and preserve authoritative HTTP denial status before consuming an
optional error body. Name the account on every read and write: pass
`expectedAccount(issuer, subject)` as the transport's `expectedAccount`. A 409 `account_mismatch`
(the token now names another account) is `accountMismatch`: `flush` leaves the operation pending
and throws it, and the app ends the sign-in. Replay of that outbox stays suspended (every `flush`
throws it) until `resume` once the account is signed in again. The native helpers' `enqueue` takes
the category's clear generation and an optional admission, and their journals adopt clear generations
from answers, refusals and `adoptClearGenerations` (`docs/sdk.md`, "Clear generations in the native
helpers"). Use `flush`'s acknowledgement callback to update or invalidate any list
projection the app caches. The callback is not durable; on startup, compare `pending()` with the
operation IDs the projections last reflected and invalidate the targets whose IDs are gone.

### Clear generations: revision and snapshot (native)

The native journal (`AccountSyncOutbox`, Swift and Kotlin) keeps a `revision` that rises by exactly one in
the same compare-and-set as every committed change and never goes down; a new scope starts at 0, and a
journal written by an earlier SDK reads as 0 until its first change. `clearStateSnapshot()` returns
`AccountSyncClearState(revision, generations, epochs, pendingRefusals)` from one read of one document, and
every change returns the state it committed (`AccountSyncClearAdoption.state`,
`forgetClearGenerationWithState`, `adoptConfirmedLowerGenerationWithState`, `clearWithState`,
and `onClearState`, in an overload of `flush` and `refresh` that adds it after `onCleared`; the earlier
signatures are unchanged). Apps mirror it by revision, publishing only a strictly newer
one, and use the snapshot instead of reading generations, epochs and refusals separately or re-reading in
a loop: separate reads can each match while their combination never existed. The details are in
`docs/sdk.md` ("Clear generations in the native helpers").

### Clear generations (TypeScript)

Every change carries its category's clear generation (`api/fixtures/clear-generation-cases.json`;
`accountSyncCategory`, `clearGenerationCategory`, `parseClearGenerationsHeader`,
`adoptedClearGenerations`). The journal keeps them in the sidecar collection `outbox-clear`
(`{"version":1,"generations":{...},"adopting":[...]}`) next to `outbox`: every live entry of a
category was queued under the sidecar's generation for it.

- `enqueue(..., now, clearGeneration, admission?)` and `enqueuePatch(..., now, clearGeneration,
  admission?)` check the token inside the journal mutation (after the journal read, the sidecar is
  read): another generation, or a category being adopted, throws `cleared`; a refusing admission
  (phase `enqueue`) throws `refused`. A category the sidecar does not hold learns the token first.
- `flush(transport, authority, clock, maximum, admission?)` skips categories being adopted and
  changes the admission refuses at claim, and sends each mutation with `clearGeneration`. The
  transport's third argument is the send gate: `await gate.revalidate()` as the last await before
  fetch (it re-reads the shared sidecar, so another owner's adoption is seen), then call `gate()`
  and fetch in the same synchronous step, and send nothing when it answers false (the change is
  withheld: released unsent, its attempt returned, no backoff). An adoption written between that
  read and fetch is not seen; Core's 409 refuses that write. A 409 `user_data_erased` must reach the outbox as
  `AccountSyncClearedError(category, clearGenerations)`: the refusal is adopted, the write and every
  change of a changed category are dropped, `onCleared` listeners get `(changes, dropped)`, and the
  flush carries on.
- `refresh` and `flush` answers adopt greater values from `AccountSyncResult.clearGenerations`;
  apps adopt what they learn elsewhere (every `Velvet-Clear-Generations` header) through
  `adoptClearGenerations(learned, refused?)`. An adoption writes the sidecar (generations, and the
  categories in `adopting`), drops those categories' changes in every state and their
  observations, then clears `adopting`; any open finishes an interrupted adoption first. Each entry
  records the generation it was queued under (`clearGeneration`), and every attempt of the drop
  reads the sidecar again: only changes not queued under the generation now held are dropped, so a
  finisher that lost its write to another owner never drops a change made after the clear.
  Entries of a journal written before the sidecar existed are dropped on its first open.
- A read is kept only when its answer names its category's generation and that is the one held. A
  receipt, or a 409 `user_data_erased`, without its category's generation is not recorded: that
  category is not sent (`staleClearGenerations()`) until generations that report it are adopted
  (read `GET /api/v1/user-data`).

## Managed downloads

Pin the offline authorization context only through the trusted authenticated server connection.
The token's own key is not a trust anchor. `downloads.add` accepts an exact media identity and
server-issued grant. Apps also pass the selected `CanonicalScene` to `add`. The SDK validates the exact
library/scene/edition/presentation/rendition and blob hash/size before deduplication, keeps only the
selected rendition, and persists a bounded catalog snapshot with its job. `list` and `open` return
that snapshot, preserving projection, stereo, crop, eye order and codec/container metadata after
restart or ordinary browse-policy expiry. It is display/render metadata, never new authorization.
Legacy byte-only jobs have no snapshot; apps must not invent geometry for them. Schedule `run`, and expose `list`, `pause`, `retry`, `renew`, and `cancel`.
The generated-client HTTP adapter preserves range, Content-Range, ETag, total size and bounded
body delivery. The SDK persists resumable immutable chunks and verifies the final SHA-256.
Streaming buffers are not downloads.

`downloads.open` returns an opaque bounded range reader, not a remote URL or bearer capability.
Attach its required invalidation callback to immediate player stop. When the reader's expiry
timer stops it, the callback runs on a shared pool of four threads (later ones wait in order; one
still waiting when the session is retired is not delivered); keep it short and thread-safe, and do
not call the download manager from it. The SDK checks exact media,
account/environment/key trust, signed permissions, the playback grant (below) and a durable clock
high-water mark. At most two verified chunks are buffered per reader to support small native player reads.

All runtime times are epoch **milliseconds**. The standalone grant-verifier time arguments and
JWS `iat/exp` claims are epoch **seconds**. Download authorizations are capped at thirty days and the
server's shorter retention policy.

## Offline playback grants

Local playback needs an **offline playback grant**: a server-signed
token (`typ: velvet-offline-grant+jwt`, the same pinned key) for one downloaded rendition on this
installation of this account, with its own lifetime (at most seven days, the download authorization
and the policy retention) and revocation. `open` and every `read` verify it: signature, account,
installation, exact media and content, expiry and the durable clock high-water mark. When it
expires an open reader stops and `open` throws `authorization`; the bytes stay for a new grant.

A fresh effective policy for the library also applies when there is one: a denial deletes the files
(invalidating readers first), a tighter rendering/bitrate policy can require renewal, and XR modes
need it. A missing or expired policy does not block a granted download (the earlier five-minute
limit is gone). A policy that disallows offline storage still removes everything.

When the device is online, apps:

1. pass the installation id (`downloads.installationId()`, or their own UUID given to
   `OfflineAccountSession(installationId:)`) to `issueOfflinePlaybackGrant` after a download is added
   and attach the token with `attachPlaybackGrant`, or simply
2. call `refreshPlaybackGrants(status:issue:authority:)` with closures that call the generated
   `checkOfflinePlaybackGrants` and `issueOfflinePlaybackGrant` operations. It adds the grants it
   asks about to a validation fence before each request (and does not send one it cannot fence),
   sending at most 1000 ids per request;
   an entry goes only with its written answer, so an answer lost to a crash or a failed write
   leaves that grant unplayable, and refused if attached again, until it is asked again. A revoked
   grant ends its download job for good: every reader of that grant stops in memory at once (a
   failed or slow write cannot keep it playing), the bytes of every job holding it are deleted, and
   a tombstone keeps that grant refused for every job until it expires, across restarts. The job refuses `renew` and `retry`; download the media again with
   `add`, which makes a new job. Expired, unknown or unanswered grants are dropped (the bytes stay),
   and a grant is asked for every other download without one or past its refresh time. Call it on
   reconnect and periodically while online. The closures must not call back into the download
   manager or its session, from their own task or thread or by hopping to another: such a call
   throws `reentrantOperation` (the Swift session's non-throwing `retire` is exempt: it only
   invalidates memory, and the refresh then stops with `closed`). No lock is held while they run, so playback, `open` and `list` keep
   working.
3. At sign-out, call `revokeOfflinePlaybackGrants` with scope `installation` before `close`.

Account retirement and key/account replacement are terminal for existing admissions. Revocation
reaches a disconnected device at the latest when its grant expires. Revoking grants does not stop a
signed-in session from asking for new ones: for a stolen or lost device, revoke its session
credentials (or the account's download authority or policy) as well. This is bounded offline
authorization, not a hardware DRM claim; the installation id is not a hardware binding.

## Account binding

`EffectiveClientPolicy.accountId` names the account a policy belongs to (the offline context's
`subject`). The session binds one account, only from an authenticated source
(`OfflineAccountSession(accountId:)` or the pinned offline context), keeps the binding in its own
document and restores it before any store is used. A policy never binds it. Another account's policy
is refused everywhere: `admit` throws `accountMismatch`, the cache, outbox and downloads treat it as
no fresh policy, and `enforcePolicy` deletes nothing on its say-so (nor on any other policy `admit`
rejects).

Apps still need a platform range-reader adapter, explicit
local-playback admission, background scheduling, storage controls and reconnect integration.
Never manufacture a fresh global client policy to play an authorized local movie.

## Policy changes

Call `OfflineAccountSession.enforcePolicy(policy, now)` whenever the effective policy changes and
when the held policy expires (pass null when none is known). It stops readers and deletes
disallowed downloads, deletes cache entries the policy no longer allows, and purges the sync
journal. `docs/sdk.md` ("Native offline helpers") lists exactly what each store keeps.
A lapsed policy removes values read from the server but keeps the user's own sync data sealed
(unsent edits, applied writes not yet read back, counted playback sessions): plaintext in protected
app storage, refused by every read until a fresh policy arrives, not encrypted. That is the owner's
decision of 2026-11-10; `enforcePolicy(keepUnsentEdits:)` and its session constant can switch it off.
A policy that disallows offline storage removes all of it.

`downloads.list(authority)` includes a job's catalog snapshot under a fresh policy that allows
offline storage, or while the job holds an unexpired playback grant. A missing or expired policy
(including `list()` with no authority) drops the stored snapshot of a job without such a grant (identity, state, grants and chunks stay);
pass the scene to `downloads.add` again under a fresh policy. A policy that disallows
offline storage removes the job and its snapshot, and for the account also the pinned context.
