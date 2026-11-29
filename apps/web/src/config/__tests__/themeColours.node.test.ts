// @vitest-environment node

import fs from 'fs';
import path from 'path';
import { fileURLToPath } from 'url';
import resolveConfig from 'tailwindcss/resolveConfig';

import { describe, expect, it } from 'vitest';

import tailwindConfig from '../../../tailwind.config.js';

// A colour class naming a family or shade the Tailwind theme does not define generates no CSS,
// so it silently renders nothing: plum-* buttons had no fill, and an unknown border colour
// falls back to the preflight default, a light grey. The velvet plum accent is the
// crimson family; noir and pearl have only the shades the theme lists.
const webRoot = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '../../..');
const sourceRoot = path.join(webRoot, 'src');
const thisFile = fileURLToPath(import.meta.url);

const themeColours = (): Set<string> => {
  const colours = resolveConfig(tailwindConfig).theme.colors as Record<string, unknown>;
  const known = new Set<string>();
  for (const [family, value] of Object.entries(colours)) {
    if (value && typeof value === 'object') {
      for (const shade of Object.keys(value)) known.add(`${family}-${shade}`);
    }
  }
  return known;
};

// Every Tailwind utility that takes a colour, with any variant before it and any opacity after.
const colourClass =
  /(?<![\w-])(?:bg|text|border(?:-[trblxyse])?|ring(?:-offset)?|from|via|to|divide|outline|decoration|accent|caret|fill|stroke|placeholder|shadow)-([a-z]+)-(\d{2,3})(?![\w-])/g;

const unknownColourMatches = (text: string, known: Set<string>): RegExpMatchArray[] =>
  [...text.matchAll(colourClass)].filter((match) => !known.has(`${match[1]}-${match[2]}`));

const unknownColourClasses = (text: string, known: Set<string>): string[] =>
  unknownColourMatches(text, known).map((match) => match[0]);

// Reading every source file is real I/O, so the whole-tree scan gets more than the default five
// seconds: a busy machine (a parallel build) pushed it past that while nothing was wrong.
const SOURCE_SCAN_TIMEOUT_MS = 30_000;

const sourceFiles = (dir: string): string[] =>
  fs.readdirSync(dir, { withFileTypes: true }).flatMap((entry) => {
    const entryPath = path.join(dir, entry.name);
    if (entry.isDirectory()) {
      // Compiled message catalogs are generated and hold no class names.
      return entryPath === path.join(sourceRoot, 'locales') ? [] : sourceFiles(entryPath);
    }
    return /\.(tsx?|jsx?|css)$/.test(entry.name) && entryPath !== thisFile ? [entryPath] : [];
  });

describe('theme colours', () => {
  const known = themeColours();

  it('recognises theme colours and rejects colours the theme does not define', () => {
    expect(
      unknownColourClasses(
        'bg-crimson-600 hover:text-pearl-100 border-noir-700 text-emerald-300 bg-black/80 ' +
          'focus-visible:ring-crimson-400 bg-crimson-900/30 text-sm border-t',
        known
      )
    ).toEqual([]);
    expect(
      unknownColourClasses(
        'bg-plum-700 hover:border-noir-750 focus-visible:outline-amethyst-400 ' +
          'ring-plum-400/50 text-pearl-700 accent-plum-500 decoration-plum-700',
        known
      )
    ).toEqual([
      'bg-plum-700',
      'border-noir-750',
      'outline-amethyst-400',
      'ring-plum-400',
      'text-pearl-700',
      'accent-plum-500',
      'decoration-plum-700',
    ]);
  });

  it(
    'uses only colours the Tailwind theme defines',
    () => {
      // One pass over each whole file; a line number is worked out only for an offender.
      const offenders = sourceFiles(sourceRoot).flatMap((file) => {
        const text = fs.readFileSync(file, 'utf8');
        return unknownColourMatches(text, known).map((match) => {
          const line = text.slice(0, match.index).split('\n').length;
          return `${path.relative(webRoot, file)}:${line} ${match[0]}`;
        });
      });
      expect(offenders).toEqual([]);
    },
    SOURCE_SCAN_TIMEOUT_MS
  );
});
