# Direct Linux installation

The supported direct-install path uses the release archive, a dedicated `velvet` system account,
and systemd. It never downloads dependencies at service startup.

1. Verify the release archive against its published SHA-256 checksum before extracting it.
2. Install `velvet-server` as `/usr/local/bin/velvet-server`, the bundled `ffmpeg`/`ffprobe`
   executables under `/usr/local/lib/velvet-media`, the archive's `share/velvet/plugins` directory
   (the first-party plugins) as `/usr/local/share/velvet/plugins`, and its `share/licenses`
   directory, read-only, as `/usr/share/licenses/velvet-server`: it holds the licence texts and
   copyright notices that must accompany the bundled FFmpeg, under `ffmpeg/<library>/`. The bundled
   `ffmpeg` is statically linked and needs only glibc 2.28 or newer (the newest glibc symbol the
   amd64 build uses); for hardware transcoding install a VAAPI driver such as `mesa-va-drivers` or
   `intel-media-va-driver`.
3. Create `/data/{generated,backups,exports,extensions,instance,velvet}` and `/media`; make `/data`
   owned by `velvet:velvet` with mode `0750`, and keep `/media` read-only to that account.
4. Install `velvet-server.service` under `/etc/systemd/system`, copy the environment example to
   `/etc/velvet/velvet-server.env`, set mode `0600`, and configure the database and authentication.
5. Run `systemctl daemon-reload && systemctl enable --now velvet-server`, then inspect `/readyz`,
   `/api/v1/system/info`, and `/api/v1/system/media-capabilities`.

Migrations are embedded and run before readiness on every start. Back up before replacing the
binary. Rollback across a schema change requires restoring the matching pre-upgrade installation
backup; running an older binary against a newer schema is intentionally rejected.

The base unit is software-only because `PrivateDevices=true`. Hardware acceleration is an explicit
operator choice: create a systemd drop-in that sets `PrivateDevices=false`, grants only the required
`DeviceAllow=` entries, and adds the service account to the host's render/video group. Never grant
blanket device access.
