# Interactive devices

Web drives devices using per-session scripts from Core. The `interactiveDevicesAllowed` policy gates the controls.

## Driver slot

Bundled `TimedActionDriver` implementations in `src/modules/interactive/drivers/` load on Connect.

| Driver              | Transport                                                                     | Mode                |
| ------------------- | ----------------------------------------------------------------------------- | ------------------- |
| Intiface Central    | Buttplug v3 over WebSocket for Bluetooth devices, including Handy and Lovense | Stream, timed moves |
| The Handy (Wi-Fi)   | HSSP through Handy's cloud                                                    | Scheduled           |
| Lovense (Game Mode) | Lovense Remote's local API (`/command`)                                       | Stream              |

- **Handy** uses v3 with an Application ID, required for firmware 4. Legacy v2 supports firmware 3 at 1x only.
- **Lovense** uses Intiface by default. Direct access requires written consent and a build with
  `VITE_INTERACTIVE_LOVENSE_DIRECT=true`. See the [Game Mode output mapping](../src/modules/interactive/drivers/lovense.ts).

## Playback safety

- Connect requires user action. Stop stays visible while a driver is selected and broadcasts
  `velvet:interactive-emergency-stop`.
- Output stops on pause, seek, buffering, end, error, tab or page hide, source changes, policy
  changes that disable it, and timeouts (1 s for commands, 15 s for setup).
- Drivers without `rateScaling` hold at speeds other than 1x.
- Browser-local tuning can only tighten range and speed limits. Scheduled drivers receive the limited script.

## Variant choice

Choices are per scene and axis. They stay in the browser unless `timedActionChoicesAvailable`
enables sync through `home-rails.v9`.

## Handy script delivery

Handy uploads CSV by default. **Fetch from this server** needs `VELVET_EXTERNAL_PLAYBACK_PUBLIC_ORIGIN`
and grants access to one script for up to 10 minutes or until the session ends. V3 fetches over
public HTTPS. V2 fetches on the device. Handy falls back to upload when a link is unavailable or
limits change the script.
