# Seam ledger

Every upstream file a Bloem commit changes, with the commit and why. Check this list first when an
upstream merge conflicts, and add to it in the same commit that touches a new upstream file.

These paths are Bloem-only and are not seams: `bloem/`, `docs/bloem/`, `docs/superpowers/`
(specs and plans).

To check the list is complete: `git diff --stat <upstream tag> bloem -- . ':!bloem' ':!docs/bloem' ':!docs/superpowers'`
must show exactly the files below.

| Upstream file | Commit | Why |
| --- | --- | --- |
| `apps/web/src/server/cross-site-request-guard.js` | `ea7a737` | Sign-out was always rejected (`cross_site_request_rejected`). Web sends `Referrer-Policy: no-referrer`, under which browsers send `Origin: null` on the sign-out form's POST. The guard now accepts `Origin: null` only with `Sec-Fetch-Site: same-origin`, which a page cannot set; `null` with same-site, cross-site or no `Sec-Fetch-Site` stays rejected. Drop this seam if upstream fixes sign-out itself. |
| `apps/web/src/server/__tests__/cross-site-request-guard.test.js` | `ea7a737` | Tests for the rule above. |
