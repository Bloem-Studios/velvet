import assert from "node:assert/strict";
import { createHash } from "node:crypto";
import { readFile, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { resolve } from "node:path";
import { nameMatchKey, nameMatchKeyWords } from "../dist/index.js";

// Compares the port with Core over every Unicode scalar: Core's words for X and "trans"+X, hashed
// per block (internal/contentcategory/conformance_test.go generates the fixture). This must hold
// whatever Unicode version the JavaScript engine has.
const fixture = JSON.parse(
  await readFile(
    resolve(import.meta.dirname, "../../../api/fixtures/name-match-key-conformance.json"),
    "utf8",
  ),
);
const started = Date.now();
const mismatches = [];
for (let block = 0; block < fixture.blocks.length; block++) {
  let lines = "";
  const first = block * fixture.blockSize;
  for (let codePoint = first; codePoint < first + fixture.blockSize && codePoint <= 0x10ffff; codePoint++) {
    if (codePoint >= 0xd800 && codePoint <= 0xdfff) continue;
    const scalar = String.fromCodePoint(codePoint);
    lines += `${nameMatchKeyWords(scalar).join(" ")}\n${nameMatchKeyWords(`trans${scalar}`).join(" ")}\n`;
  }
  const hash = createHash("sha256").update(lines, "utf8").digest("hex").slice(0, 16);
  if (hash !== fixture.blocks[block]) {
    const path = resolve(tmpdir(), `name-match-key-block-${block}.txt`);
    await writeFile(path, lines);
    mismatches.push(
      `block ${block} (U+${first.toString(16).toUpperCase()}): these words are in ${path}; ` +
        `compare with VELVET_CONFORMANCE_BLOCK=${block} go test ./internal/contentcategory ` +
        `-run TestNameMatchKeyConformanceFixture -v`,
    );
  }
}
assert.deepEqual(mismatches, [], `words differ from Core (Unicode ${fixture.unicodeVersion})`);
for (const { name, key, words } of fixture.streamSafe) {
  assert.equal(nameMatchKey(name), key, `key of ${JSON.stringify(name)}`);
  assert.deepEqual(nameMatchKeyWords(name), words, `words of ${JSON.stringify(name)}`);
}
console.log(
  `name match key conformance: ${fixture.blocks.length} blocks and ${fixture.streamSafe.length} ` +
    `stream-safe cases match Core (Unicode ${fixture.unicodeVersion}, engine Unicode ` +
    `${process.versions.unicode}) in ${((Date.now() - started) / 1000).toFixed(1)} s`,
);
