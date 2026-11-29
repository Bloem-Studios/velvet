# Offline Stash import

Velvet imports the JSON export produced by Stash `v0.31.1`. The importer never opens a Stash
database, calls a Stash endpoint, or writes to the source deployment.

The ZIP must keep Stash's standard `scenes/`, `performers/`, `studios/`, `tags/`, `movies/`,
`files/`, `images/`, and `galleries/` layout. It must also contain `velvet-manifest.json`:

```json
{
  "stashVersion": "v0.31.1",
  "localIds": {
    "scenes/example.abcd.json": "123",
    "performers/example.json": "456"
  }
}
```

The mapping is exported through the source deployment's supported API/export tooling before it is
retired. It exists because Stash's JSON filenames do not reliably retain local numeric IDs. Velvet
uses those values only as namespaced aliases such as `stash:old-home:scene`; canonical Velvet IDs
remain stable UUIDs derived from the deployment namespace and exported identity.

Always call the plan endpoint first. It reports every create, association, explicit path remap,
ambiguity, exclusion, and unsupported value without mutation. Applying the same archive again is
idempotent and resumes a partially completed image/gallery phase. Source roots must be mapped to an
existing Velvet library source and a source-relative target prefix. Host roots are never persisted
in the portable catalog.

The import request is bounded to a 64 MiB ZIP, 100,000 entries, 8 MiB per entry, and 256 MiB expanded.
Embedded artwork is reported for review rather than interpreted as a generated-cache filename.
Funscript file records are handed back to the normal scanner so the concrete rendition binding and
validation rules remain identical to native Velvet discovery.
