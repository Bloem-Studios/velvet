# Server-managed client policy

Velvet resolves presentation and delivery policy in Core. Web, mobile, TV, XR,
and protocol adapters consume the same effective policy and cannot broaden it.

## Scope and precedence

Policies may be attached to the installation, a library, a role, a user, or a
device class. All matching scopes are combined restrictively:

- a deny at any scope wins;
- numeric limits use the smallest non-zero value;
- allowed rendition classes use intersection;
- omitted values inherit from less-specific matching scopes.

The resolved response contains the source scope revisions and a short expiry.
Clients must fail closed when the policy is absent, malformed, or expired. They
may cache it only until `expiresAt` and must refresh it at least every five
minutes.

## Enforcement

Core rejects image and gallery reads when imagery is disabled, rejects original
or offline delivery outside the allowed rendition classes, clamps playback
quality to the effective envelope, and records download quotas by owner,
library, and rendition. Existing media and generated assets are retained; policy
changes affect visibility and delivery, not catalog ownership.

Clients must not issue image requests, decode images, or retain image caches
while imagery is disabled. A restrictive policy change purges client image
caches. Playback resources re-check policy and revoke sessions that are no
longer allowed.

Administrative writes use optimistic revisions, are audited without customer
paths or subject identifiers, and can be previewed before publication. Demo and
production policy rows are isolated by environment.

