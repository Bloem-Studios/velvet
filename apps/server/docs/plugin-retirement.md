# Installed Stash workflow retirement

Velvet does not load or execute Stash plugin directories. The installed behavior set observed on
2026-08-12 is tracked in the embedded manifest at
`internal/pluginretirement/manifest.json`. Operators can inspect the same report through
`GET /api/v1/system/info` under `legacyPluginRetirement`.

Each entry has one of three dispositions:

- `native`: the behavior is implemented by a versioned Velvet API and tested without Stash.
- `extension`: the behavior is allowed only through Velvet's digest-verified, permissioned, out-of-process
  extension contract.
- `retired`: the legacy mechanism is intentionally unavailable; the entry names the safe operator
  replacement.

The report is release evidence, not a compatibility loader. Package IDs and upstream file paths are
never accepted as execution instructions. Metadata, gallery, marker, parsing, dedupe, artwork,
timed-action, statistics, and tag workflows operate on canonical Velvet identities. Arbitrary
userscript injection and runtime GitHub scraper execution are intentionally retired.

Run the Stash-disabled conformance check with:

```sh
sh ./scripts/run-stash-disabled-conformance.sh
```

The release fixture runs the retained metadata, parsing, dedupe, generated-artwork, timed-action,
storage, and public HTTP workflow suites with Stash configuration removed. The manifest test also
fails if an installed behavior loses its disposition or references an operation absent from the
published OpenAPI contract.
