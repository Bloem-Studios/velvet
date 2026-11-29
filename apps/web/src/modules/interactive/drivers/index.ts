import { registerIncludedTimedActionPlugin } from '../timedActionPlugin';
import {
  handyTimedActionPlugin,
  intifaceTimedActionPlugin,
  lovenseTimedActionPlugin,
} from './descriptors';

// First-party drivers bundled with Web as built-in client plugins.
for (const plugin of [
  intifaceTimedActionPlugin,
  handyTimedActionPlugin,
  lovenseTimedActionPlugin,
]) {
  registerIncludedTimedActionPlugin(plugin);
}
