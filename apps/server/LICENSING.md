# Velvet Server licensing

Copyright 2026 Velvet Project contributors.

Velvet uses a path-based licensing model. A more specific entry in this table overrides the
repository default. An SPDX identifier names the controlling license; the complete legal texts
are included in `LICENSE` and `LICENSES/`.

| Material | License |
| --- | --- |
| Core server | `AGPL-3.0-only` |
| `api/**` | `Apache-2.0` |
| `sdk/**` | `Apache-2.0` |
| `examples/extensions/**` | `Apache-2.0` |
| `demo/corpus/**` (project-made fixtures and captions) | `CC0-1.0` |
| `demo/corpus/media/flat/Big_Buck_Bunny_720p_30s.mp4` | `CC-BY-3.0` (Blender Foundation; attribution in `demo/corpus/LICENSE.md`) |
| `docs/**` | `CC-BY-4.0` |

For CC BY documentation, a suitable attribution is: “Velvet documentation, copyright Velvet
Project contributors,” with a link to the source repository and an indication of changes.

The AGPL applies to the server source and modifications to it, including when the modified server
is used to provide a service over a network. It does not automatically change the license of a
separate work that communicates with Velvet only through the documented API or extension
protocol. The Apache-licensed SDK, schema, and examples are provided specifically so independent
clients and extensions can be built without inheriting the core application's license.

First-party production extensions should normally use `AGPL-3.0-or-later` in their own
repositories. An extension may use a different license only when its repository says so
explicitly. Installing an extension does not change the license of Velvet Server or of another
extension.

Third-party and generated dependencies, vendored material, toolchains, container base images, and
the packaged FFmpeg executable remain under their own licenses and notices. Their inclusion does
not relicense them under the licenses above. See dependency manifests, generated SBOMs, and the
media notice of velvet-base, the server image's base (`media/NOTICE.md` there, installed at
`/usr/share/licenses/velvet-server/NOTICE.md`), for those terms.

The repository-wide policy, including the Web app (`AGPL-3.0-only`), is the root
[`LICENSING.md`](../../LICENSING.md); this file states the same model for paths inside `apps/server`.

This policy describes the project's licensing intent; it is not legal advice.
