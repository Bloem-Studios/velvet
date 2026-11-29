# Out-of-process extension example

`catalog-counter` demonstrates the bounded v1 stdin/stdout contract. `user-data` is the optional
first-party synchronization package for favorites, history, resume, ordered playlists,
preferences, exclusions, saved views, and recommendation inputs. They are source-only and are not
built into, installed by, or enabled in the Velvet Server image.

Build the executable as WASI (`GOOS=wasip1 GOARCH=wasm go build -o catalog-counter.wasm
./catalog-counter`), package it with the adjacent manifest, calculate the package digest, and sign
that digest with an Ed25519 publisher key. Installation still stops at administrator review; the
example cannot subscribe to `catalog.changed` or run `health` until the matching grants are approved.

`metadata-provider-fake` and `home-rails-fake` are test-only providers for the `metadata-provider.v1`
and `.v2` and `home-rails` host contracts; Core's contract tests build them.
