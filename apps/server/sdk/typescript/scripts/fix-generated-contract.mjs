import { readFile, writeFile } from 'node:fs/promises';

const generatedTypes = new URL('../src/generated/types.gen.ts', import.meta.url);
const source = await readFile(generatedTypes, 'utf8');
const broadType = '    stashRuntimeRequired: boolean;';
const literalType = '    stashRuntimeRequired: false;';
const occurrences = source.split(broadType).length - 1;

if (occurrences !== 1) {
  throw new Error(`Expected exactly one generated stashRuntimeRequired boolean, found ${occurrences}.`);
}

await writeFile(generatedTypes, source.replace(broadType, literalType));
