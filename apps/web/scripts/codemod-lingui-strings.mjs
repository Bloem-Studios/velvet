#!/usr/bin/env node

import fs from 'node:fs/promises';
import path from 'node:path';
import { parse } from '@babel/parser';
import traverseModule from '@babel/traverse';
import generateModule from '@babel/generator';
import * as t from '@babel/types';

const traverse = traverseModule.default;
const generate = generateModule.default;

const REPO_ROOT = process.cwd();
const SRC_ROOT = path.join(REPO_ROOT, 'src');
const SOURCE_EXTENSIONS = new Set(['.ts', '.tsx', '.js', '.jsx']);

const TRANSLATABLE_ATTRIBUTE_NAMES = new Set([
  'alt',
  'aria-description',
  'aria-label',
  'aria-placeholder',
  'aria-roledescription',
  'placeholder',
  'title',
]);

const TRANSLATABLE_OBJECT_KEYS = new Set([
  'ariaLabel',
  'description',
  'emptyState',
  'errorMessage',
  'helperText',
  'label',
  'message',
  'placeholder',
  'subtitle',
  'text',
  'title',
]);

const PROMPT_CALL_NAMES = new Set(['alert', 'confirm', 'prompt']);

const parseOptions = {
  sourceType: 'module',
  plugins: ['typescript', 'jsx', 'importAttributes'],
};

const IGNORED_PATH_SEGMENTS = ['/__tests__/', '/test/', '/locales/'];
const IGNORED_FILE_PATTERNS = [/\.d\.ts$/, /\.test\.[jt]sx?$/, /\.spec\.[jt]sx?$/];

const isReadableString = (value) => /[A-Za-z0-9]/.test(value);

const normalizeWhitespace = (value) => value.replace(/\s+/g, ' ').trim();

const escapeForTemplateRaw = (value) =>
  value.replace(/\\/g, '\\\\').replace(/`/g, '\\`').replace(/\$\{/g, '\\${');

const toTemplateLiteral = (value) => {
  const raw = escapeForTemplateRaw(value);
  return t.templateLiteral([t.templateElement({ raw, cooked: value }, true)], []);
};

const toTaggedTranslation = (value) =>
  t.taggedTemplateExpression(t.identifier('t'), toTemplateLiteral(value));

const jsxIdentifierName = (nameNode) => {
  if (t.isJSXIdentifier(nameNode)) return nameNode.name;
  if (t.isJSXMemberExpression(nameNode)) return nameNode.property.name;
  return null;
};

const shouldSkipFile = (absolutePath) => {
  const normalized = absolutePath.replaceAll(path.sep, '/');
  const extension = path.extname(absolutePath);
  if (!SOURCE_EXTENSIONS.has(extension)) return true;
  if (IGNORED_PATH_SEGMENTS.some((segment) => normalized.includes(segment))) return true;
  if (IGNORED_FILE_PATTERNS.some((pattern) => pattern.test(normalized))) return true;
  return false;
};

const collectSourceFiles = async (rootPath) => {
  const entries = await fs.readdir(rootPath, { withFileTypes: true });
  const files = [];

  for (const entry of entries) {
    const fullPath = path.join(rootPath, entry.name);
    if (entry.isDirectory()) {
      files.push(...(await collectSourceFiles(fullPath)));
      continue;
    }

    if (entry.isFile() && !shouldSkipFile(fullPath)) {
      files.push(fullPath);
    }
  }

  return files;
};

const isInsideTransComponent = (pathRef) =>
  Boolean(
    pathRef.findParent((candidate) => {
      if (!candidate.isJSXElement()) return false;
      const componentName = jsxIdentifierName(candidate.node.openingElement.name);
      return componentName === 'Trans';
    })
  );

const isPromptCall = (callee) => {
  if (t.isIdentifier(callee)) {
    return PROMPT_CALL_NAMES.has(callee.name);
  }

  if (
    t.isMemberExpression(callee) &&
    t.isIdentifier(callee.property) &&
    PROMPT_CALL_NAMES.has(callee.property.name)
  ) {
    return true;
  }

  return false;
};

const ensureNamedImport = (programPath, source, importedName) => {
  let importPath = null;

  for (const nodePath of programPath.get('body')) {
    if (!nodePath.isImportDeclaration()) continue;
    if (nodePath.node.source.value !== source) continue;
    importPath = nodePath;
    break;
  }

  if (!importPath) {
    const newImport = t.importDeclaration(
      [t.importSpecifier(t.identifier(importedName), t.identifier(importedName))],
      t.stringLiteral(source)
    );

    const bodyPaths = programPath.get('body');
    const lastImportIndex = bodyPaths.reduce(
      (lastIdx, nodePath, currentIndex) => (nodePath.isImportDeclaration() ? currentIndex : lastIdx),
      -1
    );

    if (lastImportIndex >= 0) {
      bodyPaths[lastImportIndex].insertAfter(newImport);
    } else {
      programPath.unshiftContainer('body', newImport);
    }

    return;
  }

  const alreadyPresent = importPath.node.specifiers.some(
    (specifier) => t.isImportSpecifier(specifier) && specifier.imported.name === importedName
  );

  if (!alreadyPresent) {
    importPath.pushContainer(
      'specifiers',
      t.importSpecifier(t.identifier(importedName), t.identifier(importedName))
    );
  }
};

const buildTransReplacementNodes = (rawText) => {
  const leadingWhitespace = rawText.match(/^\s*/)?.[0] ?? '';
  const trailingWhitespace = rawText.match(/\s*$/)?.[0] ?? '';
  const coreText = rawText.slice(leadingWhitespace.length, rawText.length - trailingWhitespace.length);
  const normalizedCoreText = normalizeWhitespace(coreText);

  if (!normalizedCoreText || !isReadableString(normalizedCoreText)) {
    return null;
  }

  const translatedNode = t.jsxElement(
    t.jsxOpeningElement(t.jsxIdentifier('Trans'), [], false),
    t.jsxClosingElement(t.jsxIdentifier('Trans')),
    [t.jsxText(normalizedCoreText)],
    false
  );

  const replacements = [];
  if (leadingWhitespace) replacements.push(t.jsxText(leadingWhitespace));
  replacements.push(translatedNode);
  if (trailingWhitespace) replacements.push(t.jsxText(trailingWhitespace));

  return replacements;
};

const getObjectPropertyName = (keyNode) => {
  if (t.isIdentifier(keyNode)) return keyNode.name;
  if (t.isStringLiteral(keyNode)) return keyNode.value;
  return null;
};

const extractStaticTemplateValue = (templateLiteral) => {
  if (templateLiteral.expressions.length > 0) return null;
  const cooked = templateLiteral.quasis[0]?.value?.cooked ?? null;
  return cooked;
};

const transformFile = async (filePath) => {
  const sourceCode = await fs.readFile(filePath, 'utf8');
  const ast = parse(sourceCode, parseOptions);

  let touched = false;
  let needsTransImport = false;
  let needsTImport = false;

  traverse(ast, {
    JSXText(pathRef) {
      if (isInsideTransComponent(pathRef)) return;

      const replacementNodes = buildTransReplacementNodes(pathRef.node.value);
      if (!replacementNodes) return;

      touched = true;
      needsTransImport = true;

      if (replacementNodes.length === 1) {
        pathRef.replaceWith(replacementNodes[0]);
      } else {
        pathRef.replaceWithMultiple(replacementNodes);
      }
    },

    JSXAttribute(pathRef) {
      const attributeName = jsxIdentifierName(pathRef.node.name);
      if (!attributeName || !TRANSLATABLE_ATTRIBUTE_NAMES.has(attributeName)) return;

      if (!t.isStringLiteral(pathRef.node.value)) return;
      if (!isReadableString(pathRef.node.value.value)) return;

      pathRef.node.value = t.jsxExpressionContainer(toTaggedTranslation(pathRef.node.value.value));
      touched = true;
      needsTImport = true;
    },

    ObjectProperty(pathRef) {
      const propertyName = getObjectPropertyName(pathRef.node.key);
      if (!propertyName || !TRANSLATABLE_OBJECT_KEYS.has(propertyName)) return;
      if (!t.isStringLiteral(pathRef.node.value)) return;
      if (!isReadableString(pathRef.node.value.value)) return;

      pathRef.node.value = toTaggedTranslation(pathRef.node.value.value);
      touched = true;
      needsTImport = true;
    },

    CallExpression(pathRef) {
      if (!isPromptCall(pathRef.node.callee)) return;
      const firstArgument = pathRef.node.arguments[0];
      if (!firstArgument) return;

      if (t.isStringLiteral(firstArgument) && isReadableString(firstArgument.value)) {
        pathRef.node.arguments[0] = toTaggedTranslation(firstArgument.value);
        touched = true;
        needsTImport = true;
        return;
      }

      if (t.isTemplateLiteral(firstArgument)) {
        const staticValue = extractStaticTemplateValue(firstArgument);
        if (!staticValue || !isReadableString(staticValue)) return;
        pathRef.node.arguments[0] = toTaggedTranslation(staticValue);
        touched = true;
        needsTImport = true;
      }
    },
  });

  if (!touched) {
    return { changed: false };
  }

  traverse(ast, {
    Program(programPath) {
      if (needsTransImport) {
        ensureNamedImport(programPath, '@lingui/react/macro', 'Trans');
      }
      if (needsTImport) {
        ensureNamedImport(programPath, '@lingui/core/macro', 't');
      }
      programPath.stop();
    },
  });

  const transformed = generate(ast, { retainLines: true }, sourceCode).code;
  if (transformed === sourceCode) {
    return { changed: false };
  }

  await fs.writeFile(filePath, transformed, 'utf8');
  return { changed: true };
};

const main = async () => {
  const sourceFiles = await collectSourceFiles(SRC_ROOT);
  let changedCount = 0;
  let processedCount = 0;

  for (const filePath of sourceFiles) {
    try {
      processedCount += 1;
      const result = await transformFile(filePath);
      if (result.changed) {
        changedCount += 1;
      }
    } catch (error) {
      console.warn(`Skipped ${path.relative(REPO_ROOT, filePath)}: ${String(error)}`);
    }
  }

  console.log(
    JSON.stringify(
      {
        processedFiles: processedCount,
        changedFiles: changedCount,
      },
      null,
      2
    )
  );
};

void main();
