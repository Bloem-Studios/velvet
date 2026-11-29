# Gallery imports and ordering

Velvet reuses its existing enabled-provider refresh and library scan flows. This change does
not enable a provider, grant outbound access, install a scraper, or add a new download service.

## Photo collections versus artwork

- Dedicated performer-gallery feeds import photo sets. Their photographs and galleries appear
  in normal Images/Galleries browsing and discovery.
- Stash-box performer, studio, and scene image sets are artwork: portraits, logos, covers, and
  alternatives. They remain available by authorized ID and to entity artwork selection, but
  are excluded from ordinary image/gallery browsing, search, and corresponding counts.
- Images that also have a user-owned local/archive location remain browsable, including while
  that location is disabled/offline. A deliberately assembled manual gallery does not silently
  reclassify its managed artwork as an imported photo set.
- Classification is recorded in the catalog independently of file paths and storage backend.
  Managed provider sources still do not become user scan locations. No files are deleted.

The distinction follows the supported adapter contract, not a guess based on a filename or
image contents. Arbitrary remote photo sites and S3 bucket scanning are not added here.

## Default and manual ordering

New folder galleries use case-insensitive natural filename ordering: `1`, `2`, `0003`, `10`.
Large digit runs do not overflow. Case/zero-padding ties have a deterministic byte-order fallback.
ZIP galleries preserve archive member order; provider galleries preserve the provider's sequence.

An explicit gallery `PATCH` containing `items` or `chapters` establishes manual ordering.
Refresh then keeps surviving images in their saved relative order with chapter assignments,
appends new images in source order, and removes members no longer present in that source set.
Intentional repeated positions for the same image are retained; repeated refreshes do not
append additional copies. API edits containing only a name/description do not establish manual
ordering; the current Web editor submits the full sequence when saving a gallery.

An explicit `coverImageId` edit establishes a manual cover independently of order. Refresh
does not choose a different cover, even if that photo leaves the set. Existing unavailable
original/artwork state continues to describe whether the selected cover can be delivered.
Otherwise, the first image is the automatic cover and a changed cover invalidates only its
automatic artwork binding. Explicit artwork selections remain protected.

Source-offline/failed scans do not treat absence as deletion. A successfully scanned folder
with no remaining media retains the existing scanner's empty-folder removal behavior.

## Upgrade and portability

Migration `20260920003000` adds gallery import classification and manual-order/cover authority.
Old records cannot reliably reveal whether their sequence was manually chosen, so the upgrade
preserves all existing sequences and nonempty cover selections. **Natural sorting becomes the
default for newly discovered folder galleries, not a forced reordering of existing galleries.**
Known provider galleries are classified using their library-scoped provider namespace/adapter.
Unknown or custom/manual galleries are not guessed to be artwork.

Version-1 portable gallery snapshots gain an optional `importPolicy` object with
`providerContentRole`, `manualOrder`, and `manualCover`. The role is omitted for non-provider
galleries. Updated SDKs include this additive field.
Current exports preserve policy through restore, even without source locations. Older snapshots
without policy are still accepted and their supplied order/cover is protected; they do not carry
enough information to recover unknown provider classification on a different installation.

Gallery read/edit request shapes are unchanged. No new Web reordering controls, reset-to-source
control, or capture-date sorting UI is added by this server-focused change.

## Verification boundaries

Tests use the scan and catalog HTTP APIs with disposable local fixtures, the provider import
boundary, and real PostgreSQL databases. They cover numeric sorting, provider/ZIP order, manual
choices, new/removed items, repeats, failed/offline scans, database reopen, pagination,
search/statistics, legacy upgrade, and portable export/import. Source bytes are not decoded by
these ordering tests; thumbnail generation is outside this change's verification scope.

This branch is independent of the optional S3 managed-storage branch. Integrate and verify both
before deploying together. No production migration, provider refresh, deployment, or push was
performed as part of this work.
