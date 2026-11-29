import { t } from '@lingui/core/macro';

import type { TimedActionDriver, TimedActionPluginDescriptor } from '../timedActionPlugin';
import { lazyTimedActionDriver } from './lazyDriver';

// Descriptors stay small; each driver's code loads on the first Connect.

export const handyTimedActionPlugin: TimedActionPluginDescriptor = {
  id: 'app.velvet.interactive.handy',
  name: 'The Handy (Wi-Fi)',
  included: true,
  defaultEnabled: false,
  notice: () =>
    t`Commands and scripts for the Handy over Wi-Fi go through Handy's servers. Use Intiface for Bluetooth.`,
  settings: [
    { key: 'connectionKey', label: () => t`Connection key`, kind: 'secret' },
    {
      key: 'applicationId',
      label: () => t`Application ID`,
      kind: 'text',
      help: () =>
        t`Optional. Use the ID from Handy's developer portal if your device asks for one.`,
    },
    {
      key: 'delivery',
      label: () => t`Script delivery`,
      kind: 'select',
      options: [
        { value: 'upload', label: () => t`Upload a copy to Handy's hosting` },
        { value: 'link', label: () => t`Let the device fetch it from this server` },
      ],
      help: () =>
        t`The device can fetch from this server only when the server has a public HTTPS address.`,
    },
  ],
  createDriver: (context) =>
    lazyTimedActionDriver('app.velvet.interactive.handy', () =>
      import('./handy').then((module): TimedActionDriver => new module.HandyDriver(context))
    ),
};

export const intifaceTimedActionPlugin: TimedActionPluginDescriptor = {
  id: 'app.velvet.interactive.intiface',
  name: 'Intiface Central',
  included: true,
  defaultEnabled: false,
  settings: [
    {
      key: 'address',
      label: () => t`Intiface address`,
      kind: 'text',
      placeholder: 'ws://127.0.0.1:12345',
      help: () => t`Start the server in Intiface Central first. Bluetooth devices connect there.`,
    },
  ],
  createDriver: (context) =>
    lazyTimedActionDriver('app.velvet.interactive.intiface', () =>
      import('./intiface').then((module): TimedActionDriver => new module.IntifaceDriver(context))
    ),
};

export const lovenseTimedActionPlugin: TimedActionPluginDescriptor = {
  id: 'app.velvet.interactive.lovense',
  name: 'Lovense Connect',
  included: true,
  defaultEnabled: false,
  settings: [
    {
      key: 'address',
      label: () => t`Lovense Connect address`,
      kind: 'text',
      placeholder: 'https://192-168-1-2.lovense.club:30010',
      help: () => t`Shown in the Lovense Remote app under Game Mode.`,
    },
  ],
  createDriver: (context) =>
    lazyTimedActionDriver('app.velvet.interactive.lovense', () =>
      import('./lovense').then((module): TimedActionDriver => new module.LovenseDriver(context))
    ),
};
