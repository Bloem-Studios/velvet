import { readFile, writeFile } from 'node:fs/promises';

// Swift cannot synthesize a RawRepresentable enum whose raw type is Bool.
// Keep the public contract's boolean constant, but generate a Bool DTO for native
// clients rather than the invalid enum emitted by OpenAPI Generator 7.24.
const [target] = process.argv.slice(2);
if (!target) throw new Error('usage: prepare-native-openapi.mjs <copied-openapi.yaml>');
const source = await readFile(target, 'utf8');
// Kotlin's generator collapses an inline enum in additionalProperties into a
// scalar enum. Preserve the dictionary in native DTOs; the public schema keeps
// validating the allowed choice values at the server.
let nativeSource = source
  .replace(/type: boolean, const: (?:true|false)/g, 'type: boolean')
  .replace(/additionalProperties: \{ type: string, enum: \[wanted, ignored\] \}/g,
    'additionalProperties: { type: string }');
// Kotlin's global NON_ABSENT policy otherwise omits this required nullable
// field, changing an explicit deletion into a malformed request. Keep the fix
// in generator inputs; generated clients are still regenerated normally.
const mutationModel = /    AccountSyncMutation:\n[\s\S]*?(?=\n    [A-Za-z][A-Za-z0-9]*:)/;
if (!mutationModel.test(nativeSource)) throw new Error('AccountSyncMutation schema missing');
nativeSource = nativeSource.replace(mutationModel, (model) => model.replace(
  "        value:\n          type: [object, 'null']",
  "        value:\n          x-field-extra-annotation: '@get:com.fasterxml.jackson.annotation.JsonInclude(value = com.fasterxml.jackson.annotation.JsonInclude.Include.ALWAYS, content = com.fasterxml.jackson.annotation.JsonInclude.Include.ALWAYS)'\n          type: [object, 'null']"
));
await writeFile(target, nativeSource);
