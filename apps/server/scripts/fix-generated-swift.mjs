import { readFile, writeFile } from 'node:fs/promises';

const [target] = process.argv.slice(2);
if (!target) {
  throw new Error('usage: fix-generated-swift.mjs <URLSessionImplementations.swift>');
}

let source = await readFile(target, 'utf8');

// OpenAPI Generator 7.27+ already gates these imports on capability, so the
// client builds on Linux Swift as generated. Older templates are patched below.
if (
  source.includes('#if canImport(FoundationNetworking)\nimport FoundationNetworking\n#endif') &&
  source.includes('#if canImport(MobileCoreServices)\nimport MobileCoreServices\n#endif') &&
  !source.includes('#if !os(macOS)\nimport MobileCoreServices')
) {
  process.exit(0);
}

const foundationImport = 'import Foundation\n';
if (!source.includes(foundationImport)) {
  throw new Error('generated Swift client omitted the Foundation import');
}
source = source.replace(
  foundationImport,
  `${foundationImport}#if canImport(FoundationNetworking)\nimport FoundationNetworking\n#endif\n`
);

const mobileImport = '#if !os(macOS)\nimport MobileCoreServices\n#endif';
if (!source.includes(mobileImport)) {
  throw new Error('generated Swift client changed its MobileCoreServices import template');
}
source = source.replace(
  mobileImport,
  '#if canImport(MobileCoreServices)\nimport MobileCoreServices\n#endif'
);

const legacyMIME = `        } else {
            if let uti = UTTypeCreatePreferredIdentifierForTag(kUTTagClassFilenameExtension, pathExtension as NSString, nil)?.takeRetainedValue(),
                    let mimetype = UTTypeCopyPreferredTagWithClass(uti, kUTTagClassMIMEType)?.takeRetainedValue() {
                return mimetype as String
            }
            return "application/octet-stream"
        }`;
if (!source.includes(legacyMIME)) {
  throw new Error('generated Swift client changed its legacy MIME template');
}
source = source.replace(
  legacyMIME,
  `        } else {
            #if canImport(MobileCoreServices)
            if let uti = UTTypeCreatePreferredIdentifierForTag(kUTTagClassFilenameExtension, pathExtension as NSString, nil)?.takeRetainedValue(),
                    let mimetype = UTTypeCopyPreferredTagWithClass(uti, kUTTagClassMIMEType)?.takeRetainedValue() {
                return mimetype as String
            }
            return "application/octet-stream"
            #else
            return "application/octet-stream"
            #endif
        }`
);

await writeFile(target, source);
