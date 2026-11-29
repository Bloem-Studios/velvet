# Gallery imports and ordering

Gallery imports use the enabled-provider refresh and library scan flows.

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
image contents.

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

Upgrades preserve existing gallery sequences and nonempty cover selections. **Natural sorting becomes the
default for newly discovered folder galleries, not a forced reordering of existing galleries.**
Known provider galleries are classified using their library-scoped provider namespace/adapter.
Unknown or custom/manual galleries are not guessed to be artwork.

Version-1 portable gallery snapshots gain an optional `importPolicy` object with
`providerContentRole`, `manualOrder`, and `manualCover`. The role is omitted for non-provider
galleries.
Current exports preserve policy through restore, even without source locations. Older snapshots
without policy are still accepted and their supplied order/cover is protected; they do not carry
enough information to recover unknown provider classification on a different installation.
