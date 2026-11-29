# Interactive devices

Web drives devices itself; Core only stores scripts and serves them per playback session.
Everything stays hidden unless the server policy `interactiveDevicesAllowed` is on.

## Driver slot

`src/modules/interactive` has one slot: the `TimedActionDriver` contract. Drivers either stream
positions (`send`) or upload a script and play it (`load`, `play`, `resync`). Bundled drivers live in
`src/modules/interactive/drivers/` and load on the first Connect:

| Driver | Transport | Mode |
|---|---|---|
| Intiface Central | Buttplug v3 over WebSocket (also Bluetooth devices, including the Handy) | stream, timed moves |
| The Handy (Wi-Fi) | Handy cloud API v3, HSSP; commands pass through Handy's servers | scheduled |
| Lovense Connect | Local Connect API (`/command`) | stream, vibration level |

## Safety (in the app, not the drivers)

- Connect only from a tap. Nothing reconnects on load.
- Stop on pause, seeking, buffering, ended, error, a hidden tab, page hide, a source change, the
  policy turning off, and any command not acknowledged within 1 s (setup gets 15 s).
- Stop is always shown while a driver is chosen; it is broadcast as `velvet:interactive-emergency-stop`.
- At rates other than 1x, drivers without `rateScaling` stop until 1x.
- Per-device range and speed limits can only narrow what the driver declares. Scheduled drivers get
  the limited script. The latency offset and limits stay in this browser.

## Handy script delivery

Either the driver uploads a CSV to Handy's hosting, or the device fetches the script from Core
through a device link (`createTimedActionDeviceLink`). The link is single-script, lasts 10 minutes,
ends with the session, and needs `VELVET_EXTERNAL_PLAYBACK_PUBLIC_ORIGIN`. Handy's API refuses
private-network URLs, so the link works only on a public HTTPS address. When limits change the
script, the driver uploads instead.
