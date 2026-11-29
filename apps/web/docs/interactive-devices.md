# Interactive devices

Web drives devices itself; Core only stores scripts and serves them per playback session.
Everything stays hidden unless the server policy `interactiveDevicesAllowed` is on.

## Driver slot

`src/modules/interactive` has one slot: the `TimedActionDriver` contract. Drivers either stream
positions (`send`) or upload a script and play it (`load`, `play`, `resync`). Bundled drivers live in
`src/modules/interactive/drivers/` and load on the first Connect:

| Driver              | Transport                                                                                 | Mode                |
| ------------------- | ----------------------------------------------------------------------------------------- | ------------------- |
| Intiface Central    | Buttplug v3 over WebSocket (Bluetooth devices, including the Handy and Lovense toys)      | stream, timed moves |
| The Handy (Wi-Fi)   | Handy cloud HSSP: API v3 with the user's Application ID, else legacy v2 (firmware 3 only) | scheduled           |
| Lovense (Game Mode) | Lovense Remote's local API (`/command`), off by default                                   | stream              |

- **Handy:** with an Application ID the driver uses v3. Without one it reads `/info` over v2 and plays
  only firmware 3; firmware 4 needs an Application ID for now. v2 has no playback rate, so it holds
  at speeds other than 1x. HSP streaming is not built yet.
- **Lovense:** use Intiface. Lovense's terms need written consent for third-party apps, so the
  direct driver is off unless Web is built with `VITE_INTERACTIVE_LOVENSE_DIRECT=true`. It sends every output a toy reports: vibrate to
  Vibrate and Oscillate, stroke to Position on Solace Pro and to Thrusting, Fingering (and Vibrate
  when no vibrate script plays) elsewhere, twist to Rotate, suction to Suction and Pump, surge to Depth.

## Safety (in the app, not the drivers)

- Connect only from a tap. Nothing reconnects on load.
- Stop on pause, seeking, buffering, ended, error, a hidden tab, page hide, a source change, the
  policy turning off, and any command not acknowledged within 1 s (setup gets 15 s).
- Stop is always shown while a driver is chosen; it is broadcast as `velvet:interactive-emergency-stop`.
- At rates other than 1x, drivers without `rateScaling` stop until 1x.
- Per-device range and speed limits can only narrow what the driver declares. Scheduled drivers get
  the limited script. The latency offset and limits stay in this browser.

## Variant choice

The viewer's pick per scene and axis syncs through the user-data plugin (`home-rails.v9`) when
`timedActionChoicesAvailable` is true; otherwise it stays in this browser.

## Handy script delivery

The driver uploads a CSV to Handy's hosting by default. With "fetch from this server" it hands the
device a link (`createTimedActionDeviceLink`): single-script, 10 minutes, ends with the session, and
needs `VELVET_EXTERNAL_PLAYBACK_PUBLIC_ORIGIN`. On v3 Handy's servers fetch it, so it is used only on
a public HTTPS address; on v2 the device fetches it. Otherwise, and when limits change the script,
the driver uploads.
