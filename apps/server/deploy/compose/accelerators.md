# Accelerator device access

The default deployment is software-safe and grants no host devices. `/api/v1/system/media-capabilities`
reports Packaged, Visible, Usable, Healthy, and Eligible separately; an inaccessible device is never
selected and software remains the fallback.

Grant only the device required by the selected runtime in a local Compose override. For Linux
VAAPI/QSV, identify the stable render node and the host render-group GID first:

```yaml
services:
  velvet-server:
    devices:
      - /dev/dri/renderD128:/dev/dri/renderD128:rw
    group_add:
      - "${VELVET_RENDER_GID}"
```

The checked-in `accelerator-vaapi.example.yaml` contains this exact least-privilege override and is
rendered by release conformance. Copy it to an operator-owned file before changing the device path.

For NVIDIA, configure the NVIDIA Container Toolkit for Docker or rootless Docker, then use its CDI
device identifier in an operator-owned override. Do not mount all of `/dev`, run privileged, add
unrelated capabilities, or assume that a packaged encoder is usable. After every driver/runtime
upgrade, inspect `/api/v1/system/media-capabilities` and prove software fallback before enabling
hardware for production traffic.

Rootless device passthrough depends on host subordinate-ID, group, udev, and container-runtime
configuration. When those controls cannot expose the exact render device safely, use the rootless
software path instead.
