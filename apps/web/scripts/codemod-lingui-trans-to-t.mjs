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

const parseOptions = {
  sourceType: 'module',
  plugins: ['typescript', 'jsx', 'importAttributes'],
};

const IGNORED_PATH_SEGMENTS = ['/__tests__/', '/test/', '/locales/'];
const IGNORED_FILE_PATTERNS = [/\.d\.ts$/, /\.test\.[jt]sx?$/, /\.spec\.[jt]sx?$/];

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

const jsxIdentifierName = (nameNode) => {
  if (t.isJSXIdentifier(nameNode)) return nameNode.name;
  if (t.isJSXMemberExpression(nameNode)) return nameNode.property.name;
  return null;
};

const normalizeWhitespace = (value) => value.replace(/\s+/g, ' ').trim();
const isReadableString = (value) => /[A-Za-z0-9]/.test(value);

const escapeForTemplateRaw = (value) =>
  value.replace(/\\/g, '\\\\').replace(/`/g, '\\`').replace(/\$\{/g, '\\${');

const toTaggedTranslation = (value) => {
  const raw = escapeForTemplateRaw(value);
  return t.taggedTemplateExpression(
    t.identifier('t'),
    t.templateLiteral([t.templateElement({ raw, cooked: value }, true)], [])
  );
};

const ensureTImport = (programPath) => {
  let coreMacroImportPath = null;

  for (const nodePath of programPath.get('body')) {
    if (!nodePath.isImportDeclaration()) continue;
    if (nodePath.node.source.value !== '@lingui/core/macro') continue;
    coreMacroImportPath = nodePath;
    break;
  }

  if (!coreMacroImportPath) {
    const newImport = t.importDeclaration(
      [t.importSpecifier(t.identifier('t'), t.identifier('t'))],
      t.stringLiteral('@lingui/core/macro')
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

  const hasT = coreMacroImportPath.node.specifiers.some(
    (specifier) => t.isImportSpecifier(specifier) && specifier.imported.name === 't'
  );

  if (!hasT) {
    coreMacroImportPath.pushContainer(
      'specifiers',
      t.importSpecifier(t.identifier('t'), t.identifier('t'))
    );
  }
};

const pruneUnusedTransImport = (programPath) => {
  const importDeclPaths = programPath.get('body').filter((nodePath) => nodePath.isImportDeclaration());

  for (const importPath of importDeclPaths) {
    if (importPath.node.source.value !== '@lingui/react/macro') continue;

    const remainingSpecifiers = importPath.node.specifiers.filter((specifier) => {
      if (!t.isImportSpecifier(specifier)) return true;
      return specifier.imported.name !== 'Trans';
    });

    if (remainingSpecifiers.length === 0) {
      importPath.remove();
      continue;
    }

    if (remainingSpecifiers.length !== importPath.node.specifiers.length) {
      importPath.node.specifiers = remainingSpecifiers;
    }
  }
};

const transformFile = async (filePath) => {
  const sourceCode = await fs.readFile(filePath, 'utf8');
  const ast = parse(sourceCode, parseOptions);

  let touched = false;
  let needsTImport = false;

  traverse(ast, {
    JSXElement(pathRef) {
      const componentName = jsxIdentifierName(pathRef.node.openingElement.name);
      if (componentName !== 'Trans') return;
      if (pathRef.node.openingElement.attributes.length > 0) return;
      if (pathRef.node.children.length !== 1) return;

      const onlyChild = pathRef.node.children[0];
      if (!t.isJSXText(onlyChild)) return;

      const normalized = normalizeWhitespace(onlyChild.value);
      if (!normalized || !isReadableString(normalized)) return;

      pathRef.replaceWith(t.jsxExpressionContainer(toTaggedTranslation(normalized)));
      touched = true;
      needsTImport = true;
    },
  });

  if (!touched) {
    return { changed: false };
  }

  traverse(ast, {
    Program(programPath) {
      if (needsTImport) {
        ensureTImport(programPath);
      }
      pruneUnusedTransImport(programPath);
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
