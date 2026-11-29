# Contributing to Velvet

Thank you for your interest in Velvet. The project is early, and testers are very welcome.

## Pull requests are not accepted yet

Code contributions (pull requests) will open once the project's
[Contributor Licence Agreement](CLA.md) can be signed: the legal entity that receives the grant,
Velvet Project LLC, is still being formed. Until then, please do not open pull requests; they
will be closed unread. Bug reports, ideas and questions are welcome now, through the channels
below.

## Reporting bugs

Open a GitHub issue on this repository with:

- what you did, what you expected and what happened instead;
- the Velvet version (Settings → About, or the image tag you run) and how you deploy it (the
  compose stack in `deploy/rc/`, or something else);
- the browser or player and the operating system, for client problems;
- relevant log lines from `docker compose logs velvet-server velvet-web`.

Do not include your media file names or paths, your library's metadata, credentials, tokens, the
addresses of your server or anything else that identifies your setup. Replace them with
placeholders. Velvet's in-app problem report redacts these for you.

Security problems are different: report them privately, as [`SECURITY.md`](SECURITY.md) explains,
never in a public issue.

## Questions and ideas

A chat space is coming soon (a Matrix server). Until then, ask questions and share ideas in
GitHub issues. Please search the existing issues first.

## Building and testing

Requirements: Docker (or another OCI runtime with Compose and BuildKit), Node.js 26 with npm, and
Go (the version in `apps/server/go.mod`).

- Full gate, the way CI runs it, in Debian containers: `make check-container`
- Server only: `make server-check`
- Web app only: `make web-check`
- After an API change, regenerate the SDKs and Web consumers: `make sdk-sync`

The server image bundles the first-party plugins from a separate repository. Without that
repository, build it with `--build-arg BUNDLED_PLUGINS=optional`: the image then offers no bundled
plugins, and everything else works. `deploy/rc/build-local-images.sh` builds both images from one
revision for a local compose stack.

## Commit style

- One logical change per commit, with its tests.
- The subject is a plain sentence that says what changes, in the present tense, for example
  "Keep a scene's resume position when its file moves".
- Write tests first where practical, and run the checks for what you changed before you send it.
- Keep the API versioned: change the Server, the generated SDKs and the Web consumers together.

## Contributor Licence Agreement

Once pull requests open, every code contribution will require a signed
[Contributor Licence Agreement](CLA.md). You keep the copyright in your work; the agreement gives
Velvet Project LLC a copyright and patent licence broad enough to distribute your contribution
under the AGPL and under other licences, including commercial ones. How to sign will be described
here when signing opens.

## Conduct

Be kind and assume good faith. Velvet is a player for media you already own: do not share,
request or link to content in issues or the chat space.
