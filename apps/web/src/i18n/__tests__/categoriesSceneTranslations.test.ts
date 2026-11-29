import fs from 'node:fs';
import path from 'node:path';
import { describe, expect, it } from 'vitest';

// Every viewer-facing string the Categories page and the scene page layout added or renamed
// is translated in each non-English catalog.
const VIEWER_STRINGS = [
  'Categories',
  'All tags',
  'Featured',
  'Featured categories could not be loaded.',
  'Featured categories are being prepared.',
  'Category',
  'Content type',
  'Content type: {currentLabel}',
  'Choose the content type used by browse and search surfaces.',
  'Try a different filter or content type.',
  'Starring',
  'Duration',
  'Release date',
  'Resolution',
  'FPS',
  'Degree',
  'Format',
  'Scene details',
  'Features',
  'Interactive script',
  'Cowgirl',
  'Doggystyle',
  'Missionary',
  'Standing',
  'Read full description',
  'Show shorter description',
  'Fisheye',
  '{degrees}° fisheye',
  ', choose a version',
  // Position chips name where they jump.
  ', jump to {time}',
];
const LOCALES = ['es', 'fr', 'de', 'ja', 'ru', 'fa', 'it', 'pt', 'ar', 'he'];

const escape = (value: string) => value.replace(/[.*+?^${}()|[\]\\]/g, '\\$&');

describe('Categories and scene page translations', () => {
  it.each(LOCALES)('translates every new viewer string in %s', (locale) => {
    const catalog = fs.readFileSync(
      path.join(process.cwd(), 'src', 'locales', locale, 'messages.po'),
      'utf8'
    );
    const untranslated = VIEWER_STRINGS.filter((msgid) => {
      const match = catalog.match(new RegExp(`\\nmsgid "${escape(msgid)}"\\nmsgstr "(.*)"\\n`));
      return !match || match[1] === '';
    });
    expect(untranslated).toEqual([]);
    // Placeholders survive translation.
    expect(catalog).toMatch(/msgid "\{degrees\}° fisheye"\nmsgstr "[^"]*\{degrees\}[^"]*"/);
    expect(catalog).toMatch(/msgid ", jump to \{time\}"\nmsgstr "[^"]*\{time\}[^"]*"/);
  });

  // Every letter of a translation is in its locale's script, so no look-alike from another
  // alphabet (an Arabic ب in a Hebrew word) reaches a screen reader.
  // Script_Extensions, so a letter several scripts use (Japanese ー is Script=Common) counts.
  const SCRIPTS: Record<string, RegExp> = {
    es: /\p{scx=Latin}/u,
    fr: /\p{scx=Latin}/u,
    de: /\p{scx=Latin}/u,
    it: /\p{scx=Latin}/u,
    pt: /\p{scx=Latin}/u,
    ru: /\p{scx=Cyrillic}/u,
    fa: /\p{scx=Arabic}/u,
    ar: /\p{scx=Arabic}/u,
    he: /\p{scx=Hebrew}/u,
    ja: /[\p{scx=Hiragana}\p{scx=Katakana}\p{scx=Han}]/u,
  };
  const letters = (text: string) =>
    [...text.replace(/\{\w+\}/g, '')].filter((char) => /\p{L}/u.test(char));
  const outsideScript = (locale: string, text: string) =>
    letters(text).filter((char) => !SCRIPTS[locale].test(char));

  it('accepts letters a script shares with others and rejects another alphabet', () => {
    // ー (U+30FC) is Script=Common but used by Hiragana and Katakana (Script_Extensions).
    expect(outsideScript('ja', '、{time} にシーク')).toEqual([]);
    expect(outsideScript('ja', 'ジャンプ、ゲーム')).toEqual([]);
    expect(outsideScript('he', ', מעبר אל {time}')).toEqual(['ب']);
    expect(outsideScript('ru', ', пeрейти к {time}')).toEqual(['e']);
  });

  it.each(LOCALES)('writes the jump destination in the script of %s', (locale) => {
    const catalog = fs.readFileSync(
      path.join(process.cwd(), 'src', 'locales', locale, 'messages.po'),
      'utf8'
    );
    const translation = catalog.match(/\nmsgid ", jump to \{time\}"\nmsgstr "(.*)"\n/)?.[1] ?? '';
    expect(letters(translation).length).toBeGreaterThan(0);
    expect(outsideScript(locale, translation)).toEqual([]);
  });
});
