# VR route surfaces

Velvet Web serves headsets through one route.

## Current routes

| Route    | Status           | Purpose                                                            |
| -------- | ---------------- | ------------------------------------------------------------------ |
| `/deovr` | Protocol surface | DeoVR-compatible API and the browser handoff to the DeoVR app.     |

VR playback goes through the DeoVR app; Web serves `/deovr` only with `VR_ENABLED=true` and
`VELVET_SERVER_CATALOG_TOKEN`. Velvet Web has no in-browser VR player.

## Removed addresses

These addresses, and anything below them, open Home:

- the Big Screen TV browser surface: `/bigscreen`, `/bigscreen/scene/:id`, `/bigscreen-landing`
  and `/tv`. TVs use the native Android TV and Apple TV apps;
- the headset entry pages: `/vr`, `/vr-landing` (headset landing page)
  and `/vr/scene/:id` (headset scene player);
- the in-browser VR hub: `/hub`.

Do not add new routes under these addresses.

## Feature placement

- Downloads for headset users belong on the standard scene page (`/scene/:id`), as for every browser.
- DeoVR protocol behavior belongs under `/deovr` and its handoff helpers.
