# Performer identity repair review

- Library: `0197aaaa-0000-7000-8000-000000000001`
- Preview version: 5
- Digest: `718a886c9f98e652d730f8d718a5f4c38f4ebff06d75e5526f69a66386b90c35`
- Inputs fingerprint: `d02636a2c00247e34bd702b90916817a733e0d62b5ec559e720b72dbd1098d18` (SHA-256 of the preview's `inputs`)
- Actions: 5

Applying this preview changes this library's performers exactly as this document lists, action by action, and nothing else. Before changing anything, the apply checks that the file still matches its digest and that the library still matches the fingerprint above; if anything changed since the preview, it stops without changing anything. Every split and correction it makes is recorded with an event ID and can be undone on its own. Review suggestions are never merged automatically: an administrator decides each one later.

Names of existing performers link to their pages. Performers this preview creates are not linked: they do not exist until it is applied.

## What it changes

- 2 performers examined.
- 3 performers checked by the one-word-name rule.
- 5 provider IDs attached by name only are moved to 4 new performers across 8 scenes.
- 1 group of provider IDs with the same name at the same studio network joins the new performer of another group instead of making its own, so no merge is needed later.
- 1 review suggestion pairs a new performer with an existing performer of the same name at a shared studio network; none is merged.
- 2 provider IDs with a full name stay where they are: the rule only moves one-word names.
- 1 stale StashDB ID detached.
- 8 scene credits added.
- 9 scene credits removed.
- 18 credit ownership changes.
- 1 scene credited the same person twice before this plan; 0 after it.

## New performers from one-word names

Each provider ID below is attached to its performer only by a one-word name, and shares no scene with the IDs the performer keeps. It moves to a new performer with its scenes. IDs from one performer with the same name whose scenes are all at one studio network share one new performer.

### Split from [**Marzipan**](<https://velvet.example.test/performer/0197aaaa-0000-7000-8000-000000000101>) (`0197aaaa-0000-7000-8000-000000000101`)

It keeps 1 provider ID and 2 scenes.

- **Marzipan** (*new*): 1 provider ID, 1 scene
  - Provider IDs: stash-box:example.org `ex-77`
  - Studios: Example South Studio
- **Marzipan** (*new*): 1 provider ID, 2 scenes
  - Provider IDs: theporndb `4401`
  - Studios: Example North Studio (network Example Network)

### Split from [**Quokka**](<https://velvet.example.test/performer/0197aaaa-0000-7000-8000-000000000201>) (`0197aaaa-0000-7000-8000-000000000201`)

It keeps 1 provider ID and 1 scene.

- **Quokka** (*new*): 2 provider IDs, 4 scenes
  - Provider IDs: theporndb `7702`, theporndb `7703`
  - Studios: Example Orchard Studio (network Example Orchard Group)

### Split from [**Thimble**](<https://velvet.example.test/performer/0197aaaa-0000-7000-8000-000000000301>) (`0197aaaa-0000-7000-8000-000000000301`)

It keeps 1 provider ID and 2 scenes.

- **Pip\|\*\_\[x\]\(http\://evil\.test\)\`&lt;b&gt;hi&lt;/b&gt; second line** (*new*): 1 provider ID, 1 scene
  - Provider IDs: stash-box:example.org `` ex-`9` ``
  - Studios: Studio &lt;i&gt;Ink&lt;/i&gt; &amp; \[Co\] \| \`x\`

## Review suggestions

Each new performer below has the same name as an existing performer, and both are credited at the networks named. Nothing is merged. Each pair is listed in Administration, **Possible same performers** (Match Review), where an administrator decides later whether they are one person.

- **Quokka** (*new*), split from [**Quokka**](<https://velvet.example.test/performer/0197aaaa-0000-7000-8000-000000000201>) (`0197aaaa-0000-7000-8000-000000000201`), and [existing performer](<https://velvet.example.test/performer/0197aaaa-0000-7000-8000-000000000290>) (`0197aaaa-0000-7000-8000-000000000290`): shared network Example Orchard Group

## Other actions

### Stale StashDB IDs detached (1 action)

A later cast replaced each ID below with another ID the performer holds, and no current StashDB cast credits it.

- [**Sample Stale**](<https://velvet.example.test/performer/0197aaaa-0000-7000-8000-000000000401>) (`0197aaaa-0000-7000-8000-000000000401`): detaches stashdb `5d3c0000-0000-4000-8000-0000000000ff`

### Duplicate credits corrected (1 action)

Each scene below credited one person twice; the duplicate credit is removed.

- [**Sample Doubled**](<https://velvet.example.test/performer/0197aaaa-0000-7000-8000-000000000601>) (`0197aaaa-0000-7000-8000-000000000601`) to [**Sample Doubled**](<https://velvet.example.test/performer/0197aaaa-0000-7000-8000-000000000602>) (`0197aaaa-0000-7000-8000-000000000602`): 1 credit change

### Credit changes

The actions change 17 credits of 8 performers on 9 scenes, the new performers' credits included. The totals above count them by kind.

### Proposals closed

These corrections settle open proposals, which close when they apply.

- 1 proposal for [**Sample Doubled**](<https://velvet.example.test/performer/0197aaaa-0000-7000-8000-000000000601>) (`0197aaaa-0000-7000-8000-000000000601`) and [**Sample Doubled**](<https://velvet.example.test/performer/0197aaaa-0000-7000-8000-000000000602>) (`0197aaaa-0000-7000-8000-000000000602`)

## Most affected performers

1. [**Quokka**](<https://velvet.example.test/performer/0197aaaa-0000-7000-8000-000000000201>) (`0197aaaa-0000-7000-8000-000000000201`): 4 scenes
2. **Quokka** (*new*), split from [**Quokka**](<https://velvet.example.test/performer/0197aaaa-0000-7000-8000-000000000201>) (`0197aaaa-0000-7000-8000-000000000201`): 4 scenes
3. [**Marzipan**](<https://velvet.example.test/performer/0197aaaa-0000-7000-8000-000000000101>) (`0197aaaa-0000-7000-8000-000000000101`): 3 scenes
4. **Marzipan** (*new*), split from [**Marzipan**](<https://velvet.example.test/performer/0197aaaa-0000-7000-8000-000000000101>) (`0197aaaa-0000-7000-8000-000000000101`): 2 scenes
5. **Marzipan** (*new*), split from [**Marzipan**](<https://velvet.example.test/performer/0197aaaa-0000-7000-8000-000000000101>) (`0197aaaa-0000-7000-8000-000000000101`): 1 scene
6. [**Thimble**](<https://velvet.example.test/performer/0197aaaa-0000-7000-8000-000000000301>) (`0197aaaa-0000-7000-8000-000000000301`): 1 scene
7. **Pip\|\*\_\[x\]\(http\://evil\.test\)\`&lt;b&gt;hi&lt;/b&gt; second line** (*new*), split from [**Thimble**](<https://velvet.example.test/performer/0197aaaa-0000-7000-8000-000000000301>) (`0197aaaa-0000-7000-8000-000000000301`): 1 scene
8. [**Sample Doubled**](<https://velvet.example.test/performer/0197aaaa-0000-7000-8000-000000000601>) (`0197aaaa-0000-7000-8000-000000000601`): 1 scene

## How to approve and apply

1. Read every section above. If anything is wrong, do not apply: fix the library and run `--repair-preview` again.
2. Keep Core stopped, and apply the exact JSON file this document was made from (digest `718a886c9f98e652d730f8d718a5f4c38f4ebff06d75e5526f69a66386b90c35`):

   ```sh
   velvet-performer-identity --library '0197aaaa-0000-7000-8000-000000000001' \
     --apply-repair-preview 'testdata/repair-preview.json' > performer-identity-repair-applied.json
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
