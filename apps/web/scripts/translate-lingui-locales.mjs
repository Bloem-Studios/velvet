#!/usr/bin/env node

import fs from 'node:fs/promises';
import path from 'node:path';
import { pathToFileURL } from 'node:url';
import { formatter } from '@lingui/format-po';

const SOURCE_LOCALE = 'en';
const TARGET_LOCALES = ['es', 'fr', 'de', 'ja', 'ru', 'fa', 'it', 'pt', 'ar', 'he'];
const CONCURRENCY = 5;

const LOCALE_DIR = path.join(process.cwd(), 'src', 'locales');
const poFormatter = formatter();
const PRESERVED_SINGLE_TOKEN_LABELS = new Set([
  'API',
  'DeoVR',
  'Handy',
  'Jellyfin',
  'Lovense',
  'SQLite',
  'Stash',
  'Valkey',
  'Vidstack',
  'VR',
  'XR',
]);

const wait = (ms) => new Promise((resolve) => setTimeout(resolve, ms));

const needsTranslation = (text) => {
  const trimmed = text.trim();
  if (!trimmed) return false;

  // Skip purely symbolic or numeric UI tokens.
  if (!/[A-Za-z]/.test(trimmed)) return false;

  // Keep URL-like and technical identifiers as-is.
  if (/^https?:\/\//i.test(trimmed)) return false;
  if (PRESERVED_SINGLE_TOKEN_LABELS.has(trimmed)) return false;
  if (/^[A-Z0-9._/:@+-]+$/.test(trimmed)) return false;
  if (/^[A-Za-z0-9._/:@+-]*\d[A-Za-z0-9._/:@+-]*$/.test(trimmed) && !trimmed.includes(' ')) {
    return false;
  }

  return true;
};

const extractTranslatedText = (payload) => {
  if (!Array.isArray(payload) || !Array.isArray(payload[0])) {
    return null;
  }

  let translated = '';
  for (const segment of payload[0]) {
    if (Array.isArray(segment) && typeof segment[0] === 'string') {
      translated += segment[0];
    }
  }

  return translated || null;
};

// ICU argument names (`{title}`, `{count, plural, …}`) and Lingui JSX tags (`<0>`) are code, not
// copy. Machine translation sometimes translates them (`{title}` -> `{título}`), which silently
// drops the value at runtime.
const PLACEHOLDER_PATTERN = /\{\s*([^{}\s,#]+)\s*(?=[},])/g;
const TAG_PATTERN = /<\/?\d+\s*\/?>/g;

const placeholderNames = (text) => [...text.matchAll(PLACEHOLDER_PATTERN)].map((match) => match[1]);
const tagList = (text) => (text.match(TAG_PATTERN) ?? []).sort().join(' ');

// Returns the translation with source argument names restored in order, or null when the
// translation cannot be reconciled with the source (missing/extra arguments or tags).
export const reconcilePlaceholders = (source, translated) => {
  const sourceNames = placeholderNames(source);
  const translatedNames = placeholderNames(translated);
  if (sourceNames.length !== translatedNames.length) return null;
  if (tagList(source) !== tagList(translated)) return null;

  let index = 0;
  const repaired = translated.replace(PLACEHOLDER_PATTERN, (match, name) => {
    const sourceName = sourceNames[index];
    index += 1;
    return name === sourceName ? match : match.replace(name, sourceName);
  });
  return [...placeholderNames(repaired)].sort().join() === [...sourceNames].sort().join()
    ? repaired
    : null;
};

const translateOnce = async (text, locale) => {
  const params = new URLSearchParams({
    client: 'gtx',
    sl: SOURCE_LOCALE,
    tl: locale,
    dt: 't',
    q: text,
  });

  const url = `https://translate.googleapis.com/translate_a/single?${params.toString()}`;
  const controller = new AbortController();
  const timeout = setTimeout(() => controller.abort(), 15000);

  try {
    const response = await fetch(url, { signal: controller.signal });
    if (!response.ok) {
      throw new Error(`HTTP ${response.status}`);
    }

    const payload = await response.json();
    const translated = extractTranslatedText(payload);
    if (!translated) {
      throw new Error('Missing translated text in response payload');
    }

    const reconciled = reconcilePlaceholders(text, translated);
    if (reconciled === null) {
      throw new Error('Translation changed ICU arguments or tags');
    }
    return reconciled;
  } finally {
    clearTimeout(timeout);
  }
};

const translateWithRetry = async (text, locale, cache) => {
  const cacheKey = `${locale}\u0000${text}`;
  if (cache.has(cacheKey)) {
    return cache.get(cacheKey);
  }

  let lastError = null;

  for (let attempt = 0; attempt < 5; attempt += 1) {
    try {
      const translated = await translateOnce(text, locale);
      cache.set(cacheKey, translated);
      return translated;
    } catch (error) {
      lastError = error;
      const backoffMs = 300 * Math.pow(2, attempt) + Math.floor(Math.random() * 200);
      await wait(backoffMs);
    }
  }

  throw lastError ?? new Error('Translation failed with unknown error');
};

const runInPool = async (items, limit, worker) => {
  if (items.length === 0) return;

  let index = 0;

  const runners = Array.from({ length: Math.min(limit, items.length) }, async () => {
    while (index < items.length) {
      const current = index;
      index += 1;
      await worker(items[current], current);
    }
  });

  await Promise.all(runners);
};

const loadCatalog = async (locale) => {
  const filePath = path.join(LOCALE_DIR, locale, 'messages.po');
  const existing = await fs.readFile(filePath, 'utf8');
  const catalog = poFormatter.parse(existing);
  return { filePath, existing, catalog };
};

const saveCatalog = async (locale, filePath, existing, catalog) => {
  const serialized = poFormatter.serialize(catalog, {
    locale,
    sourceLocale: SOURCE_LOCALE,
    existing,
  });
  await fs.writeFile(filePath, serialized, 'utf8');
};

const main = async () => {
  const sourceCatalogRef = await loadCatalog(SOURCE_LOCALE);
  const sourceCatalog = sourceCatalogRef.catalog;
  const ids = Object.keys(sourceCatalog);
  const cache = new Map();

  for (const locale of TARGET_LOCALES) {
    const targetRef = await loadCatalog(locale);
    const targetCatalog = targetRef.catalog;

    const workItems = [];
    let repaired = 0;

    for (const id of ids) {
      const sourceEntry = sourceCatalog[id];
      const targetEntry = targetCatalog[id];
      if (!sourceEntry || !targetEntry) continue;

      const sourceMessage = sourceEntry.message ?? '';
      if (!sourceMessage) continue;

      if (typeof targetEntry.translation === 'string' && targetEntry.translation.trim()) {
        // Existing translations are kept, but broken ICU arguments are repaired or re-queued.
        const reconciled = reconcilePlaceholders(sourceMessage, targetEntry.translation);
        if (reconciled === targetEntry.translation) continue;
        repaired += 1;
        if (reconciled !== null) {
          targetEntry.translation = reconciled;
          continue;
        }
        targetEntry.translation = '';
      }

      if (!needsTranslation(sourceMessage)) {
        targetEntry.translation = sourceMessage;
        continue;
      }

      workItems.push({ id, message: sourceMessage });
    }

    let completed = 0;
    const total = workItems.length;
    const failures = [];

    if (repaired > 0) {
      console.log(`[${locale}] Repaired ${repaired} translations with broken ICU arguments.`);
    }
    console.log(`[${locale}] Translating ${total} messages...`);

    await runInPool(workItems, CONCURRENCY, async (item) => {
      try {
        const translated = await translateWithRetry(item.message, locale, cache);
        targetCatalog[item.id].translation = translated;
      } catch (error) {
        targetCatalog[item.id].translation = item.message;
        failures.push({ id: item.id, message: item.message, error: String(error) });
      } finally {
        completed += 1;
        if (completed % 50 === 0 || completed === total) {
          console.log(`[${locale}] ${completed}/${total}`);
        }
      }
    });

    await saveCatalog(locale, targetRef.filePath, targetRef.existing, targetCatalog);

    if (failures.length > 0) {
      console.warn(
        `[${locale}] ${failures.length} messages fell back to source text after retries.`
      );
    } else {
      console.log(`[${locale}] complete`);
    }
  }
};

// Run only when executed directly, so tests can import the helpers.
if (process.argv[1] && import.meta.url === pathToFileURL(process.argv[1]).href) {
  await main();
}
