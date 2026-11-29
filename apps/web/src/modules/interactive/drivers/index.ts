import { registerIncludedTimedActionPlugin } from '../timedActionPlugin';
import {
  handyTimedActionPlugin,
  intifaceTimedActionPlugin,
  lovenseTimedActionPlugin,
} from './descriptors';

// Lovense's terms need written consent for third-party apps, so Lovense toys use Intiface.
// The direct driver stays off; VITE_INTERACTIVE_LOVENSE_DIRECT=true builds it in.
export const lovenseDirectEnabled = (env: Record<string, unknown> = import.meta.env): boolean =>
  env.VITE_INTERACTIVE_LOVENSE_DIRECT === 'true';

// First-party drivers bundled with Web as built-in client plugins.
for (const plugin of [
  intifaceTimedActionPlugin,
  handyTimedActionPlugin,
  ...(lovenseDirectEnabled() ? [lovenseTimedActionPlugin] : []),
]) {
  registerIncludedTimedActionPlugin(plugin);
}
