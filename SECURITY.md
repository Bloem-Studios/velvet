# Security policy

## Reporting a vulnerability

Report vulnerabilities privately through GitHub's private vulnerability reporting on this
repository: open the **Security** tab and choose **Report a vulnerability**. Do not open a public
issue, discussion or chat message about a vulnerability that has not been fixed yet.

Please include:

- the affected component (server, Web app and gateway, an SDK, the compose stack, or a container
  image) and the version or image tag;
- what an attacker can do, and what they need first (an account, a role, network position);
- steps to reproduce it, ideally against a fresh compose stack with synthetic media;
- any proof-of-concept code, and whether you believe it is being exploited.

Do not include your own media, paths, credentials, access tokens, device identifiers or server
addresses. Use placeholders.

A report must describe a problem you have reproduced, with a proof of concept or exact steps.
Reports produced by automated or AI tools and not verified by a person are closed.

Reports are acknowledged as soon as possible. Fixes are released as new image tags, and the
advisory is published once a fix is available. Reporters are credited unless they prefer not to be.

## Supported versions

Velvet is in early pre-release. Only the latest published release receives security fixes;
upgrade to it before reporting.

## Scope

In scope:

- Velvet Server (`apps/server`) and the Web app and gateway (`apps/web`), including
  authentication, authorization and role checks, session handling, media player credentials,
  playback grants and the plugin sandbox's boundaries;
- the published container images `ghcr.io/velvet-project/velvet-server` and
  `ghcr.io/velvet-project/velvet-web`;
- the compose stack and scripts in `deploy/compose/`, where their defaults are unsafe;
- the SDKs (`apps/server/sdk`) and the API specification (`apps/server/api`).

Out of scope:

- vulnerabilities in your OIDC provider, reverse proxy, container runtime or host;
- problems that need an administrator account or access to the host to exploit, unless they let
  an administrator escape the boundaries Velvet promises (for example, the plugin sandbox);
- deployments that turned sign-in off (`VELVET_DISABLE_AUTH=true`) or exposed internal services
  contrary to the documentation;
- third-party plugins, which their authors support;
- denial of service by volume alone, and reports from automated scanners without a demonstrated
  impact.

The first-party plugins live in their own repository. Until it is public, report their
vulnerabilities here too.
