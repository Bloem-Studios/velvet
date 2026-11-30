import { registerIncludedTimedActionPlugin } from '../timedActionPlugin';
import {
  handyTimedActionPlugin,
  intifaceTimedActionPlugin,
  lovenseTimedActionPlugin,
} from './descriptors';

// Direct Lovense access requires written consent. Intiface is the default.
export const lovenseDirectEnabled = (env: Record<string, unknown> = import.meta.env): boolean =>
  env.VITE_INTERACTIVE_LOVENSE_DIRECT === 'true';

for (const plugin of [
  intifaceTimedActionPlugin,
  handyTimedActionPlugin,
  ...(lovenseDirectEnabled() ? [lovenseTimedActionPlugin] : []),
]) {
  registerIncludedTimedActionPlugin(plugin);
}
