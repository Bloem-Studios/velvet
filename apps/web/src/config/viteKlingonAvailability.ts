import { readFileSync } from 'node:fs';
import { dirname, resolve } from 'node:path';
import { formatter } from '@lingui/format-po';
import type { Plugin } from 'vite';

const po = formatter();

export const klingonAvailabilityPlugin = (): Plugin => ({
  name: 'velvet-klingon-availability',
  async transformIndexHtml(_html, { filename }) {
    const directory = resolve(dirname(filename), 'src/locales');
    const readCatalog = (locale: string) => {
      const filename = resolve(directory, locale, 'messages.po');
      return po.parse(readFileSync(filename, 'utf8'), { filename, locale, sourceLocale: 'en' });
    };
    const [english, klingon] = await Promise.all([readCatalog('en'), readCatalog('tlh')]);
    const source = Object.entries(english).filter(([, entry]) => !entry.obsolete);
    const complete =
      source.length > 0 &&
      source.every(([id]) => {
        const entry = klingon[id];
        const flags = entry?.extra?.flags;
        return (
          entry?.translation?.trim() &&
          !entry.obsolete &&
          !(Array.isArray(flags) && flags.includes('fuzzy'))
        );
      });

    if (complete) {
      return [
        { tag: 'meta', attrs: { name: 'velvet-klingon-complete' }, injectTo: 'head-prepend' },
      ];
    }
  },
});
