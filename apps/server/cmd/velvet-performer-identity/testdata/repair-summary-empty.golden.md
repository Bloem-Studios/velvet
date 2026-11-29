# Performer identity repair review

- Library: `0197aaaa-0000-7000-8000-000000000001`
- Preview version: 5
- Digest: `6c1f4d1e12d752a7f1073c1ddf9b3e4d4ea37560730cd179a6c710b63cfcd38f`
- Inputs fingerprint: `d02636a2c00247e34bd702b90916817a733e0d62b5ec559e720b72dbd1098d18` (SHA-256 of the preview's `inputs`)
- Actions: 0

Applying this preview changes this library's performers exactly as this document lists, action by action, and nothing else. Before changing anything, the apply checks that the file still matches its digest and that the library still matches the fingerprint above; if anything changed since the preview, it stops without changing anything. Every split and correction it makes is recorded with an event ID and can be undone on its own. Review suggestions are never merged automatically: an administrator decides each one later.

## What it changes

Nothing: the preview has no changes.

## How to approve and apply

1. Read every section above. If anything is wrong, do not apply: fix the library and run `--repair-preview` again.
2. Keep Core stopped, and apply the exact JSON file this document was made from (digest `6c1f4d1e12d752a7f1073c1ddf9b3e4d4ea37560730cd179a6c710b63cfcd38f`):

   ```sh
   velvet-performer-identity --library '0197aaaa-0000-7000-8000-000000000001' \
     --apply-repair-preview 'testdata/repair-preview-empty.json' > performer-identity-repair-applied.json
   ```

3. If the apply stops because the library changed, nothing was changed: run the preview and this summary again, and review the new document.

## How to undo

- The apply report lists an event ID for every split and correction. Undo one, with Core stopped:

  ```sh
  velvet-performer-identity --library '0197aaaa-0000-7000-8000-000000000001' --undo-repair-event "$EVENT_ID"
  ```

- A split can also be undone from the performer's page with **Join again**. A detachment that created several performers is undone one split event at a time.
- To undo everything, restore the backup taken before the apply.

The runbook is `docs/operations/performer-identity-backfill.md`.
