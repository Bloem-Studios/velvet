# Problem reports

A problem report is something a person sends, on purpose, to the server they are signed in to, so its
administrators can see what went wrong. Core never forwards a report anywhere. Only administrators
can read reports, and every read, download and delete is audited. The client contract is in
the **Problem reports** note in [`sdk.md`](sdk.md).

## What is stored

Reports are stored in Core's PostgreSQL database:

- `problem_reports`: one row per report, holding the description, the server snapshot taken at
  finish, the part sizes and the owner value;
- `problem_report_parts`: the received parts;
- `problem_report_chunks`: chunks of an upload that has not finished yet.

### Parts are typed, not redacted

Every value a part may hold is typed against one schema, Core's `internal/problemreports/schema.go`,
published to clients as `api/fixtures/problem-report-schema.json`. A string is one of an enum or in a
format, a number is bounded and only where the schema has a number, and a boolean is a boolean. A
part holds no free text at all. Nothing in a part is redacted any more: a value the schema doesn't
hold is dropped and counted, and an object missing a required field goes with it.

- **Recent logs** are event codes from a closed, versioned list (`api.request_failed`,
  `playback.start_failed`, `console.error`, ...), each with only its own typed fields: an HTTP status,
  an API error code, a route pattern (never a concrete URL), a request ID, a count, an enum. Console
  output is only counted, and an unhandled error keeps only its class name from a known list.
- **Recent errors** are the same: the source, a code that source defines, the status, the route
  pattern and the request ID.
- **Device and app** are enums (platform, OS family, browser family, device and presentation class),
  numeric versions, bounded screen numbers, media support answers and a BCP 47 locale (language,
  script and region only). There is no user agent and no build.
- **Playback** holds session, scene and rendition IDs, a position, a player state and an error code.

A route is also kept only as one of the server's own routes, written as the server writes it. Every
code is from a closed list, and a code that isn't becomes `other`: the API error codes Core answers
(generated from Core's source), playback failure reasons, and, in the snapshot, the job and session
failure codes Core's own packages write. Every number a client sends has an operational bound, and
none can reach 2^24, the size of an IPv4 address as a number. Numbers Core writes into the snapshot
from its own records (a session's bitrate in bits per second, queue ages and job counts) can be larger;
no client chooses them. A playback position is kept only within the owned
session's media duration as Core measured it. A string in a format is kept only when no redaction rule,
the server's own names included, would change it: a request ID that is an address, or a version that is
the server's IP, is dropped.

A request ID in a report is always one Core issued: Core answers every request with its own
`Velvet-Diagnostic-ID`, records that ID with each error answer, and logs it beside the request ID
(`diagnostic_id`). A part keeps a request ID only when it is one Core issued to the sender for an error
it still remembers, so an `X-Request-ID` a client chose never reaches a report. A screenshot is
re-encoded without its metadata. A manifest `appVersion` that isn't a numeric version (or `dev`) is
stored as `unknown`.

### The description is the only free text

The person's description, at most 2,000 characters, is the one free text a report carries. The sheet
says under the box that the server's administrators can read it. Core and the client redact it as
best effort: tokens, credentials, cookies, PINs, email addresses, home paths, hostnames and IP
addresses in every form inet_aton reads become placeholders. The rules fail closed: every dotted name
is a host unless it has one of two explicit code shapes, an encoded run that can't be decoded
completely is redacted whole, and the server's own names become `[server]`, as complete hosts only,
after every other rule. These names are the host the request reached, the public host the gateway
forwards, the external playback origin and the identity provider, each held to DNS limits and
compiled once per report. A seeded property test on Core and Web generates thousands of description
lines with secrets in every encoding the rules read, checks that none survives, and checks that both
sides produce byte-identical output.

### The server snapshot is typed too

The snapshot is built from Core's own values, each typed as it is written: a numeric version and the
build's own 40-digit commit, component health states, job types, statuses and failure codes, and the
sender's own recent error answers with their route patterns, statuses and codes, each named by Core's
own diagnostic ID for the request. A playback session's GPU is named only by its backend and index (`vaapi#0`),
never by a device path or model. A value Core can't type is left out.

### Raw chunks before the finish

An upload's chunks are stored as they arrive, unchecked, until the finish validates each part and
stores only what the schema holds. Staging is bounded (16 MiB for the whole server) and short-lived:
an upload must finish within 30 minutes, and the retention sweep, every five minutes, deletes an
expired upload with every chunk it received. A finish deletes the chunks in the transaction that
stores the parts. Chunks are not encrypted at rest: the only key Core could use is the report key,
which lives in the same database, so encryption would protect them from nobody who can read the
chunks.

### How a report names its sender

A report never stores the sender's name, email, OIDC subject or principal digest. It names the sender
in two ways, both keyed with a random 32-byte server secret, the `problem-reports.key.v1` server
setting:
- The first report sent creates the secret. Reading the report pages never does.
- If the secret goes missing while reports exist, Core answers 503 until an administrator recovers
  it (see below). Core never makes a replacement, which would orphan the existing reports, and a
  restore never installs one beside them either.

Creating the secret, storing a report, and a restore choosing the secret are serialized by one
database lock. A report is stored only while the secret its owner value came from is still the
installation's.

### Recovering a missing secret

While reports exist without their secret, the reports pages answer 503. There are two ways out:

- **Put the original secret back.** Copy the `problem-reports.key.v1` row's value from where it was
  kept: the database before it was lost, a PostgreSQL backup, or the `server_settings` table in an
  installation backup's database snapshot. Insert it with `psql` while Core is running:

  ```sql
  INSERT INTO server_settings (key, value, updated_at)
  VALUES ('problem-reports.key.v1', '<64 hex digits>', to_char(now() at time zone 'utc', 'YYYY-MM-DD"T"HH24:MI:SS"Z"'));
  ```

  Core reads the secret on every request, so the reports are reachable again at once, with their
  owners and labels as before.
- **Give the reports up.** `DELETE /api/v1/admin/problem-reports` (administrators) deletes every
  report and needs no secret. The next report sent creates a new one.

Never insert a different secret: every existing report's owner would point at nobody, and its
sender could no longer see or delete it.

- the **owner value**: HMAC-SHA256 of the principal digest. Core uses it to find a person's own reports
  (Sent reports, delete, quotas). Without the secret it can't be linked to the account.
- the **account label**: the first 12 hex characters of a second HMAC of the owner value, under a
  different purpose. Administrators see only this label, so several reports from one person show the
  same label. It can't be turned back into the owner value or the account.

## What still links a report to its sender

Some values are kept on purpose, because they are what makes a report useful. Each one can be matched
against other records that do name the account:

- **Playback session IDs** are kept only for sessions the sender owns. The scene and rendition IDs next
  to a session are replaced by that session's own, so a report never names a scene the sender's
  session didn't play.
  - Core's playback records hold each session's owner. Anyone who can read those records, directly in
    the database or through any view built on them, can tie a report to its sender through a session
    ID.
  - A scene ID also shows what was playing. This is why clients leave out scene IDs in discreet mode,
    and why the person can switch the playback part off.
- **Request IDs** in a report are Core's own diagnostic IDs. They match the server's request log lines
  (`diagnostic_id`), and through those the authorization audit events, which record the actor's subject
  digest.
- **The server snapshot** describes the sender's own recent error answers and sessions, so its timing
  lines up with the logs.
- **Timestamps, the platform, the app version and the device details** narrow down who sent a report on
  a small server, even though none of them names anyone.
- **The description** is whatever the person wrote, redacted as best effort.

The label keeps reports pseudonymous for administrators who use the reports pages. Someone with direct
database or log access can still re-identify a sender. Treat report
contents as personal data accordingly.

## Retention and deletion

- Received reports are deleted after the retention period: 14 days by default, and administrators can
  set 1 to 90 days in **Admin → Problem reports**. A per-account count and a server-wide size budget
  delete the oldest reports first.
- An upload must finish within 30 minutes of being created. After that, appends and finishes are
  refused (410), and a sweep that runs every few minutes deletes the expired upload with everything it
  received.
- A finish holds the report under a two-minute lease. If the finish crashes, the next finish takes the
  report over. The sweep, which also runs at startup, returns an abandoned report to receiving.
- A report that fails while finishing loses its description and every byte at once. Its row is
  deleted a day later, and every later send to it is answered 410 `problem_report_failed`.
- A sender can delete their own report from Sent reports. An administrator can delete one report or all
  of them.

Deleting a report removes its rows and every part at once. The rows are not overwritten in place, so:

- the old bytes stay in PostgreSQL's data files until vacuum reclaims the space. Autovacuum does this on
  its own schedule, and `VACUUM` can force it.
- the bytes stay in the write-ahead log, and in any WAL archive, until that WAL is recycled or expires
  from the archive.
- the bytes stay in every **PostgreSQL backup** taken while the report existed (`pg_dump` output,
  provider snapshots, base backups used for point-in-time recovery). Restoring one of those brings the
  report back.

Administrators control those copies where they run PostgreSQL. That means their `pg_dump` schedule and
how long they keep the dumps, their provider's snapshot retention, and their WAL archive and PITR
window (see [Persistent data and backups](deployment.md#persistent-data-and-backups)). To keep deleted
reports from lasting long, keep those windows no longer than you need.

Velvet's own **installation backups** (`velvet-server backup create`, under `/data/backups`) leave the
problem report tables out, so restoring one never brings a report back:
- A restore strips those tables from an archive made before they were left out, and checks the
  restored database against the stripped snapshot.
- Storage refuses any snapshot that still carries those tables before writing anything.

The secret and the problem report settings do travel in backups, but a restore never treats them as
conflicting:
- the target keeps its own values;
- the backed-up secret is adopted only when the target holds no report its own secret would orphan.
