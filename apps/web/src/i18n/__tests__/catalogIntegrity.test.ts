// @vitest-environment node
import { msg } from '@lingui/core/macro';
import { describe, expect, it } from 'vitest';

// The Vite Lingui plugin compiles the same PO files that Web loads at runtime.
type Token = string | [string, string?, (Record<string, Token[]> & { offset?: number })?];
type Compiled = string | Token[];
type Selector = [string, string, Record<string, Token[]> & { offset?: number }];
const catalogs = import.meta.glob<Record<string, Compiled>>('../../locales/*/messages.po', {
  eager: true,
  import: 'messages',
});
const english = catalogs['../../locales/en/messages.po'];
const niqqud = /[\u0591-\u05bd\u05bf\u05c1\u05c2\u05c4\u05c5\u05c7]/u;
// Zero locations have neither location names nor a remainder to interpolate.
const arabicZeroLocations = new Set(['OipzK1', 'cD1tv8']);

const shape = (message: Compiled, locale: string) => {
  const args = new Set<string>();
  const choices = new Set<string>();
  const errors: string[] = [];
  const tags: string[] = [];
  const walk = (tokens: Compiled) => {
    if (typeof tokens === 'string') {
      tags.push(...(tokens.match(/<\/?\d+\/?>/g) ?? []));
      if (locale === 'he' && niqqud.test(tokens)) errors.push('contains Hebrew vowel points');
      return;
    }
    for (const token of tokens) {
      if (typeof token === 'string') {
        walk(token);
        continue;
      }
      const [name, type = 'value', cases] = token;
      args.add(`${name}:${type}`);
      if (!cases || typeof cases !== 'object') continue;
      const { offset = 0, ...branches } = cases;
      const keys = Object.keys(branches).sort();
      if (type === 'plural' || type === 'selectordinal') {
        const pluralType = type === 'plural' ? 'cardinal' : 'ordinal';
        const categories = new Intl.PluralRules([locale, 'en'], { type: pluralType })
          .resolvedOptions()
          .pluralCategories.sort();
        const explicit = keys.filter((key) => /^=?\d+$/.test(key));
        const named = keys.filter((key) => !explicit.includes(key));
        choices.add(`${name}:${type}:${offset}:${explicit.join()}`);
        if (named.join() !== categories.join()) {
          errors.push(`${name}: ${type} categories ${named} (expected ${categories})`);
        }
      } else if (type === 'select') {
        choices.add(`${name}:${type}:${keys.join()}`);
      }
      Object.values(branches).forEach(walk);
    }
  };
  walk(message);
  return { args: [...args].sort(), choices: [...choices].sort(), tags: tags.sort(), errors };
};

const selectors = (message: Compiled) =>
  typeof message === 'string'
    ? []
    : message.filter(
        (token): token is Selector =>
          Array.isArray(token) &&
          ['plural', 'select', 'selectordinal'].includes(token[1] ?? '') &&
          !!token[2]
      );

const checkBranches = (
  source: Compiled,
  translation: Compiled,
  locale: string,
  id: string
): string[] => {
  const problems: string[] = [];
  for (const [name, type, cases] of selectors(translation)) {
    const sourceCases = selectors(source).find(
      ([arg, format]) => arg === name && format === type
    )?.[2];
    if (!sourceCases) continue;
    for (const [key, branch] of Object.entries(cases)) {
      if (!Array.isArray(branch)) continue;
      const sourceBranch = sourceCases[key] ?? sourceCases.other;
      if (!sourceBranch || (locale === 'ar' && key === 'zero' && arabicZeroLocations.has(id)))
        continue;
      const want = shape(sourceBranch, 'en').args;
      const got = shape(branch, locale).args;
      if (got.join() !== want.join()) {
        problems.push(`${name}/${key}: placeholders ${got} (expected ${want})`);
      }
      problems.push(...checkBranches(sourceBranch, branch, locale, id));
    }
  }
  return problems;
};

describe('shipped translation catalogs', () => {
  for (const [path, catalog] of Object.entries(catalogs)) {
    const locale = path.split('/').at(-2) ?? '';
    if (locale === 'en') continue;

    it(`${locale} keeps placeholders, rich-text tags and ICU selectors`, () => {
      const problems: string[] = [];
      for (const [id, translated] of Object.entries(catalog)) {
        const source = english[id];
        if (!source) continue;
        const want = shape(source, 'en');
        const got = shape(translated, locale);
        for (const key of ['args', 'choices', 'tags'] as const) {
          if (got[key].join() !== want[key].join()) {
            problems.push(`${id}: ${key} ${got[key]} (expected ${want[key]})`);
          }
        }
        const errors = [...got.errors, ...checkBranches(source, translated, locale, id)];
        problems.push(...errors.map((problem) => `${id}: ${problem}`));
      }
      expect(problems).toEqual([]);
    });
  }

  it.each([
    { surface: 'viewer playback actions', labels: [msg`Resume`, msg`Watch again`] },
    {
      surface: 'scene availability messages',
      labels: [msg`This scene is unavailable.`, msg`This scene could not be loaded.`],
    },
    { surface: 'settings labels', labels: [msg`General`, msg`Default`, msg`Standard`] },
    { surface: 'mail fields', labels: [msg`Signature`, msg`Subject`] },
  ])('uses distinct Klingon translations for $surface', ({ labels }) => {
    const klingon = catalogs['../../locales/tlh/messages.po'];
    const translations = labels.map(({ id }) => {
      const label = klingon[id!];
      expect(label, english[id!]?.toString()).toBeDefined();
      return typeof label === 'string' ? label : label.join('');
    });
    expect(new Set(translations).size, translations.join(' / ')).toBe(labels.length);
  });
});
