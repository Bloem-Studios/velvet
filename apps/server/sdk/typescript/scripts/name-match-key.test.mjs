import assert from "node:assert/strict";
import { readFile } from "node:fs/promises";
import { resolve } from "node:path";
import { nameMatchKey, nameMatchKeyWords } from "../dist/index.js";

// Core's namekey.Key outputs, checked by Core's internal/contentcategory tests too.
const fixture = JSON.parse(
  await readFile(
    resolve(import.meta.dirname, "../../../api/fixtures/content-category-cases.json"),
    "utf8",
  ),
);
for (const { name, key } of fixture.keys) {
  assert.equal(nameMatchKey(name), key, `key of ${JSON.stringify(name)}`);
  assert.equal(nameMatchKey(key), key, `key of key ${JSON.stringify(key)}`);
}
for (const { name, key, words } of fixture.tags) {
  assert.equal(nameMatchKey(name), key, `key of ${JSON.stringify(name)}`);
  assert.deepEqual(nameMatchKeyWords(name), words, `words of ${JSON.stringify(name)}`);
}
console.log(`name match key: ${fixture.keys.length + fixture.tags.length} cases match Core`);
