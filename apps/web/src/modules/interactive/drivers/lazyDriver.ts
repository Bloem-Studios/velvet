import type { TimedActionDriver } from '../timedActionPlugin';

// A driver whose code loads on connect. Before that, stop does nothing.
export const lazyTimedActionDriver = (
  id: string,
  load: () => Promise<TimedActionDriver>
): TimedActionDriver => {
  let driver: TimedActionDriver | null = null;
  const loaded = (): TimedActionDriver => {
    if (!driver) throw new Error('The interactive driver is not connected.');
    return driver;
  };
  return {
    id,
    connect: async (signal) => {
      driver ??= await load();
      if (signal.aborted) throw new DOMException('Connection canceled.', 'AbortError');
      await driver.connect(signal);
    },
    capabilities: () => loaded().capabilities(),
    send: (...args) => loaded().send(...args),
    stop: async () => {
      await driver?.stop();
    },
    disconnect: async () => {
      await driver?.disconnect();
    },
    load: (...args) => {
      const target = loaded();
      if (!target.load) return Promise.reject(new Error('The driver cannot load scripts.'));
      return target.load(...args);
    },
    play: (...args) => {
      const target = loaded();
      if (!target.play) return Promise.reject(new Error('The driver cannot play scripts.'));
      return target.play(...args);
    },
    resync: (...args) => loaded().resync?.(...args) ?? Promise.resolve(),
  };
};
