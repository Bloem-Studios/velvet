// The trust policy scanner behind trust-policy-guard.node.test.js.
//
// Files are parsed by the TypeScript compiler into one in-memory program, and identifiers are
// resolved through its checker, so every binding is the one lexical scope gives it (a parameter,
// let, var or inner const shadows an outer constant). Rules:
//
// - forwarded-header: a constant string or regex naming X-Forwarded-* or Forwarded, after folding
//   concatenations, templates and constant bindings.
// - raw-headers: rawHeaders or headersDistinct, which bypass Node's header object.
// - computed-header: a header read whose name does not resolve to constants, or any use of a
//   request's header bag other than reading it by constant names. A bag is `<request>.headers`,
//   and every binding that holds one: an alias, a destructure, a fallback (`|| {}`), a reassignment,
//   or a local helper's parameter that is passed one. Whole-bag uses (Object.entries/keys/values/
//   fromEntries, spreads, for...in, rest elements, returns, handing it to code the scanner cannot
//   follow) are flagged unless the bag goes through withoutForwardedHeaders, imported from
//   src/server/client-address.js by path. Bag rules apply to gateway code, where incoming client
//   requests live; browser code only sees its own fetch Requests.
// - rate-limit-import: any constant string that is the express-rate-limit module or a subpath,
//   wherever it is used (import, export...from, require, import(), createRequire loaders, tables).
// - trust-proxy: Express's `trust proxy` / `trust proxy fn` settings.
import path from 'node:path';

import ts from 'typescript';

const FORWARDED_NAME = /x-forwarded|^forwarded$/i;
const TRUST_PROXY_SETTING = /^trust proxy(?: fn)?$/i;
export const RATE_LIMIT_MODULE = /^express-rate-limit(?:\/|$)/;
const RAW_HEADER_NAMES = new Set(['rawHeaders', 'headersDistinct']);
const STRING_CASE_METHODS = new Set(['toLowerCase', 'toUpperCase', 'trim']);
const MAX_DEPTH = 12;

// Gateway code: the Node side, which receives client requests.
const GATEWAY_CODE = /^src\/(?:server\/|modules\/[^/]+\/server\/|plugins\/.+\/server\.js$)/;
// The one module whose helper may take a whole header bag.
const TRUST_POLICY_MODULE = 'src/server/client-address.js';
const BAG_HELPER = 'withoutForwardedHeaders';

// What makes a value an incoming request.
const REQUEST_NAMES = new Set(['req', 'request']);
// Members only an incoming (Node/Express) request has.
const REQUEST_MEMBERS = new Set([
  'socket',
  'ip',
  'ips',
  'originalUrl',
  'baseUrl',
  'sessionID',
  'signedCookies',
  'xhr',
  'httpVersion',
]);
// Express/Node APIs that register a request handler.
const HANDLER_REGISTRATIONS = new Set([
  'get',
  'post',
  'put',
  'patch',
  'delete',
  'head',
  'options',
  'all',
  'use',
  'param',
]);
const SERVER_FACTORIES = new Set(['createServer']);
const LISTENER_METHODS = new Set(['on', 'once', 'addListener', 'prependListener']);
const REQUEST_EVENTS = new Set([
  'request',
  'upgrade',
  'connect',
  'checkContinue',
  'checkExpectation',
]);
// Calls on a response object that mark the parameter before it as the request.
const RESPONSE_METHODS = new Set([
  'status',
  'json',
  'send',
  'sendStatus',
  'setHeader',
  'writeHead',
  'end',
  'redirect',
  'set',
  'type',
  'cookie',
  'clearCookie',
  'sendFile',
  'download',
  'render',
  'location',
  'append',
]);
// Express request methods that read one header.
const HEADER_METHODS = new Set(['get', 'header']);
// Methods that read every header of a bag (Headers-like objects).
const WHOLE_BAG_METHODS = new Set(['entries', 'keys', 'values', 'forEach']);

const COMPILER_OPTIONS = {
  allowJs: true,
  noLib: true,
  noResolve: true,
  noEmit: true,
  target: ts.ScriptTarget.Latest,
  module: ts.ModuleKind.ESNext,
  jsx: ts.JsxEmit.Preserve,
  types: [],
};
const ROOT = '/web/';

const scriptKind = (fileName) =>
  fileName.endsWith('.tsx')
    ? ts.ScriptKind.TSX
    : fileName.endsWith('.ts')
      ? ts.ScriptKind.TS
      : ts.ScriptKind.JS;

// The value of an expression built only from constant strings, else null.
const constantString = (node) => {
  if (ts.isStringLiteral(node) || ts.isNoSubstitutionTemplateLiteral(node)) return node.text;
  if (ts.isParenthesizedExpression(node)) return constantString(node.expression);
  if (ts.isBinaryExpression(node) && node.operatorToken.kind === ts.SyntaxKind.PlusToken) {
    const left = constantString(node.left);
    const right = constantString(node.right);
    return left === null || right === null ? null : left + right;
  }
  if (ts.isTemplateExpression(node)) {
    let text = node.head.text;
    for (const span of node.templateSpans) {
      const value = constantString(span.expression);
      if (value === null) return null;
      text += value + span.literal.text;
    }
    return text;
  }
  return null;
};

const unwrap = (node) => {
  let current = node;
  while (
    current &&
    (ts.isParenthesizedExpression(current) ||
      ts.isNonNullExpression(current) ||
      ts.isAsExpression(current) ||
      ts.isSatisfiesExpression(current) ||
      ts.isTypeAssertionExpression(current))
  ) {
    current = current.expression;
  }
  return current;
};

const isAssignmentTarget = (node) =>
  ts.isBinaryExpression(node.parent) &&
  node.parent.left === node &&
  node.parent.operatorToken.kind >= ts.SyntaxKind.FirstAssignment &&
  node.parent.operatorToken.kind <= ts.SyntaxKind.LastAssignment;

const isCallee = (node) => ts.isCallExpression(node.parent) && node.parent.expression === node;

const hasExportModifier = (node) =>
  Boolean(node?.modifiers?.some((modifier) => modifier.kind === ts.SyntaxKind.ExportKeyword));

const isConstVariable = (declaration) =>
  ts.isVariableDeclaration(declaration) &&
  ts.isVariableDeclarationList(declaration.parent) &&
  (declaration.parent.flags & ts.NodeFlags.Const) !== 0;

// A property name as text, when it is a constant.
const propertyNameText = (name) => {
  if (!name) return null;
  if (ts.isIdentifier(name) || ts.isStringLiteral(name) || ts.isNumericLiteral(name))
    return name.text;
  if (ts.isComputedPropertyName(name)) return constantString(name.expression);
  return null;
};

const scanSourceFile = (file, relativePath, checker) => {
  const found = new Set();
  const isGateway = GATEWAY_CODE.test(relativePath);

  // --- bindings -------------------------------------------------------------------------------

  const symbolOf = (node) => {
    if (ts.isShorthandPropertyAssignment(node)) {
      return checker.getShorthandAssignmentValueSymbol(node) ?? null;
    }
    if (
      ts.isExportSpecifier(node?.parent) &&
      node.parent.name === node &&
      !node.parent.parent?.parent?.moduleSpecifier
    ) {
      return checker.getExportSpecifierLocalTargetSymbol(node.parent) ?? null;
    }
    return checker.getSymbolAtLocation(node) ?? null;
  };
  const declarationOfSymbol = (symbol) =>
    symbol?.valueDeclaration ?? symbol?.declarations?.[0] ?? null;
  const declarationOf = (identifier) => declarationOfSymbol(symbolOf(identifier));

  // Every identifier and shorthand property in this file, by the symbol it refers to.
  let referenceIndex = null;
  const referencesOf = (symbol) => {
    if (!referenceIndex) {
      referenceIndex = new Map();
      const visit = (node) => {
        if (ts.isIdentifier(node)) {
          const target = symbolOf(node);
          if (target) {
            if (!referenceIndex.has(target)) referenceIndex.set(target, []);
            referenceIndex.get(target).push(node);
          }
        }
        ts.forEachChild(node, visit);
      };
      visit(file);
    }
    return referenceIndex.get(symbol) ?? [];
  };

  // The function's name, when it is a declaration or a const binding of a function expression.
  const functionNameOf = (fn) => {
    if (ts.isFunctionDeclaration(fn)) return fn.name ?? null;
    if (
      (ts.isArrowFunction(fn) || ts.isFunctionExpression(fn)) &&
      ts.isVariableDeclaration(fn.parent) &&
      fn.parent.initializer === fn &&
      ts.isIdentifier(fn.parent.name) &&
      isConstVariable(fn.parent)
    ) {
      return fn.parent.name;
    }
    return null;
  };

  const isExportedFunction = (fn) =>
    ts.isFunctionDeclaration(fn)
      ? hasExportModifier(fn)
      : hasExportModifier(fn.parent?.parent?.parent);

  // Every call of a local helper, or null when its callers are not all known here (it is
  // exported, an inline callback, or passed around as a value).
  const callSitesOf = (fn) => {
    const name = functionNameOf(fn);
    if (!name || isExportedFunction(fn)) return null;
    const references = referencesOf(symbolOf(name)).filter((reference) => reference !== name);
    const calls = references.map((reference) => (isCallee(reference) ? reference.parent : null));
    return calls.includes(null) ? null : calls;
  };

  // The argument a call passes for a parameter: the node, 'missing', or null when unknown.
  const argumentFor = (call, parameter) => {
    const index = call.parent && parameter.parent.parameters.indexOf(parameter);
    const args = call.arguments;
    if (args.slice(0, index + 1).some((argument) => ts.isSpreadElement(argument))) return null;
    return args[index] ?? 'missing';
  };

  // --- constant names ---------------------------------------------------------------------------

  // Every constant string an expression can be, or null when any part of it is unknown.
  const resolveNames = (node, depth = 0) => {
    if (!node || depth > MAX_DEPTH) return null;
    const value = constantString(node);
    if (value !== null) return [value];
    const next = (child) => resolveNames(child, depth + 1);
    const inner = unwrap(node);
    if (inner !== node) return next(inner);
    if (ts.isArrayLiteralExpression(node)) {
      const parts = node.elements.map(next);
      return parts.includes(null) ? null : parts.flat();
    }
    // Object.freeze([...]) and new Set([...])
    if (
      (ts.isCallExpression(node) || ts.isNewExpression(node)) &&
      node.arguments?.length === 1 &&
      /^(?:Object\.freeze|Set)$/.test(node.expression.getText(file))
    ) {
      return next(node.arguments[0]);
    }
    // name.toLowerCase(), name.toUpperCase(), name.trim()
    if (
      ts.isCallExpression(node) &&
      node.arguments.length === 0 &&
      ts.isPropertyAccessExpression(node.expression) &&
      STRING_CASE_METHODS.has(node.expression.name.text)
    ) {
      const names = next(node.expression.expression);
      return names && names.map((name) => name[node.expression.name.text]());
    }
    // A property of a constant object: TABLE.name or TABLE['name']
    if (
      (ts.isPropertyAccessExpression(node) || ts.isElementAccessExpression(node)) &&
      ts.isIdentifier(unwrap(node.expression))
    ) {
      const key = ts.isPropertyAccessExpression(node)
        ? node.name.text
        : constantString(node.argumentExpression);
      if (key === null) return null;
      const object = constObjectLiteral(unwrap(node.expression));
      const property = object?.properties.find(
        (entry) => ts.isPropertyAssignment(entry) && propertyNameText(entry.name) === key
      );
      return property ? next(property.initializer) : null;
    }
    if (!ts.isIdentifier(node)) return null;
    const declaration = declarationOf(node);
    if (!declaration) return null;
    if (isConstVariable(declaration) && ts.isIdentifier(declaration.name)) {
      // for (const name of iterable)
      const statement = declaration.parent.parent;
      if (ts.isForOfStatement(statement)) return next(statement.expression);
      return declaration.initializer ? next(declaration.initializer) : null;
    }
    // A parameter of a local helper: every call must pass known names.
    if (ts.isParameter(declaration) && ts.isIdentifier(declaration.name)) {
      const calls = callSitesOf(declaration.parent);
      if (!calls) return null;
      const parts = calls.map((call) => {
        const argument = argumentFor(call, declaration);
        if (argument === 'missing')
          return declaration.initializer ? next(declaration.initializer) : null;
        return argument ? next(argument) : null;
      });
      return parts.includes(null) ? null : parts.flat();
    }
    // let, var, destructured, imported, a function or a class: not a known constant.
    return null;
  };

  // The object literal a constant binding holds (through Object.freeze), else null.
  const constObjectLiteral = (identifier) => {
    const declaration = declarationOf(identifier);
    if (!declaration || !isConstVariable(declaration) || !declaration.initializer) return null;
    let value = unwrap(declaration.initializer);
    if (
      ts.isCallExpression(value) &&
      value.arguments.length === 1 &&
      value.expression.getText(file) === 'Object.freeze'
    ) {
      value = unwrap(value.arguments[0]);
    }
    return ts.isObjectLiteralExpression(value) ? value : null;
  };

  // --- requests and header bags ---------------------------------------------------------------

  // Symbols this file reads request-only members of (incoming.socket, incoming.originalUrl...).
  const requestMemberSymbols = new Set();
  const collectRequestMembers = (node) => {
    if (
      ts.isPropertyAccessExpression(node) &&
      REQUEST_MEMBERS.has(node.name.text) &&
      ts.isIdentifier(unwrap(node.expression))
    ) {
      const symbol = symbolOf(unwrap(node.expression));
      if (symbol) requestMemberSymbols.add(symbol);
    }
    ts.forEachChild(node, collectRequestMembers);
  };
  if (isGateway) collectRequestMembers(file);

  const registersHandler = (call, fn) => {
    if (!ts.isCallExpression(call) || !call.arguments.includes(fn)) return false;
    const callee = unwrap(call.expression);
    const name = ts.isPropertyAccessExpression(callee)
      ? callee.name.text
      : ts.isIdentifier(callee)
        ? callee.text
        : '';
    if (ts.isPropertyAccessExpression(callee) && HANDLER_REGISTRATIONS.has(name)) return true;
    if (SERVER_FACTORIES.has(name)) return true;
    if (LISTENER_METHODS.has(name)) {
      const event = call.arguments[0] && constantString(call.arguments[0]);
      return event !== null && REQUEST_EVENTS.has(event);
    }
    return false;
  };

  // Express error handlers take (err, req, res, next); everything else takes the request first.
  const requestIndexOf = (fn) => (fn.parameters.length >= 4 ? 1 : 0);

  const isRequestHandler = (fn) => {
    if (registersHandler(fn.parent, fn)) return true;
    const name = functionNameOf(fn);
    if (name) {
      const references = referencesOf(symbolOf(name)).filter((reference) => reference !== name);
      if (references.some((reference) => registersHandler(reference.parent, reference)))
        return true;
    }
    // A response parameter right after it: (req, res) => res.status(...)
    const response = fn.parameters[requestIndexOf(fn) + 1];
    if (!response || !ts.isIdentifier(response.name)) return false;
    return referencesOf(symbolOf(response.name)).some(
      (reference) =>
        ts.isPropertyAccessExpression(reference.parent) &&
        reference.parent.expression === reference &&
        RESPONSE_METHODS.has(reference.parent.name.text) &&
        isCallee(reference.parent)
    );
  };

  const memo = (compute) => {
    const values = new Map();
    return (symbol) => {
      if (!symbol) return false;
      if (values.has(symbol)) return values.get(symbol);
      values.set(symbol, false); // a cycle resolves to "no"
      const value = compute(symbol);
      values.set(symbol, value);
      return value;
    };
  };

  const isRequest = (node) => {
    const value = unwrap(node);
    if (!value) return false;
    if (ts.isIdentifier(value))
      return REQUEST_NAMES.has(value.text) || requestSymbol(symbolOf(value));
    if (ts.isPropertyAccessExpression(value)) return REQUEST_NAMES.has(value.name.text);
    return false;
  };

  const requestSymbol = memo((symbol) => {
    if (requestMemberSymbols.has(symbol)) return true;
    const declaration = declarationOfSymbol(symbol);
    if (!declaration) return false;
    if (ts.isVariableDeclaration(declaration) && ts.isIdentifier(declaration.name)) {
      return Boolean(declaration.initializer && isRequest(declaration.initializer));
    }
    if (ts.isParameter(declaration) && ts.isIdentifier(declaration.name)) {
      const fn = declaration.parent;
      return fn.parameters.indexOf(declaration) === requestIndexOf(fn) && isRequestHandler(fn);
    }
    if (ts.isBindingElement(declaration)) {
      return REQUEST_NAMES.has(
        propertyNameText(declaration.propertyName ?? declaration.name) ?? ''
      );
    }
    return false;
  });

  // Whether an object binding pattern destructures a request.
  const patternIsRequest = (pattern) => {
    const owner = pattern.parent;
    if (ts.isVariableDeclaration(owner))
      return Boolean(owner.initializer && isRequest(owner.initializer));
    if (ts.isParameter(owner)) {
      const fn = owner.parent;
      return fn.parameters.indexOf(owner) === requestIndexOf(fn) && isRequestHandler(fn);
    }
    if (ts.isBindingElement(owner)) {
      return REQUEST_NAMES.has(propertyNameText(owner.propertyName ?? owner.name) ?? '');
    }
    return false;
  };

  // Whether an object binding pattern destructures a header bag.
  const patternIsBag = (pattern) => {
    const owner = pattern.parent;
    if (ts.isVariableDeclaration(owner))
      return Boolean(owner.initializer && isBag(owner.initializer));
    if (ts.isBindingElement(owner)) {
      return (
        propertyNameText(owner.propertyName ?? owner.name) === 'headers' &&
        ts.isObjectBindingPattern(owner.parent) &&
        patternIsRequest(owner.parent)
      );
    }
    return false;
  };

  const isBag = (node) => {
    if (!isGateway) return false;
    const value = unwrap(node);
    if (!value) return false;
    if (ts.isPropertyAccessExpression(value)) {
      return value.name.text === 'headers' && isRequest(value.expression);
    }
    if (ts.isElementAccessExpression(value)) {
      return constantString(value.argumentExpression) === 'headers' && isRequest(value.expression);
    }
    if (ts.isBinaryExpression(value)) {
      const operator = value.operatorToken.kind;
      if (
        operator === ts.SyntaxKind.BarBarToken ||
        operator === ts.SyntaxKind.QuestionQuestionToken
      ) {
        return isBag(value.left) || isBag(value.right);
      }
      if (
        operator === ts.SyntaxKind.AmpersandAmpersandToken ||
        operator === ts.SyntaxKind.CommaToken
      ) {
        return isBag(value.right);
      }
      return false;
    }
    if (ts.isConditionalExpression(value)) return isBag(value.whenTrue) || isBag(value.whenFalse);
    if (ts.isIdentifier(value)) return bagSymbol(symbolOf(value));
    return false;
  };

  const bagSymbol = memo((symbol) => {
    const declaration = declarationOfSymbol(symbol);
    if (!declaration) return false;
    const assignedABag = () =>
      referencesOf(symbol).some(
        (reference) =>
          ts.isBinaryExpression(reference.parent) &&
          reference.parent.left === reference &&
          reference.parent.operatorToken.kind === ts.SyntaxKind.EqualsToken &&
          isBag(reference.parent.right)
      );
    if (ts.isVariableDeclaration(declaration) && ts.isIdentifier(declaration.name)) {
      return Boolean(declaration.initializer && isBag(declaration.initializer)) || assignedABag();
    }
    if (ts.isBindingElement(declaration) && ts.isIdentifier(declaration.name)) {
      return (
        propertyNameText(declaration.propertyName ?? declaration.name) === 'headers' &&
        patternIsRequest(declaration.parent)
      );
    }
    if (ts.isParameter(declaration) && ts.isIdentifier(declaration.name)) {
      const calls = callSitesOf(declaration.parent);
      if (!calls) return assignedABag();
      return (
        calls.some((call) => {
          const argument = argumentFor(call, declaration);
          return argument && argument !== 'missing' && isBag(argument);
        }) || assignedABag()
      );
    }
    return false;
  });

  // withoutForwardedHeaders(bag), with the helper imported from the trust policy module by path
  // (or defined there).
  const isBagHelperCall = (call) => {
    if (!ts.isCallExpression(call) || !ts.isIdentifier(unwrap(call.expression))) return false;
    const declaration = declarationOf(unwrap(call.expression));
    if (!declaration) return false;
    if (ts.isImportSpecifier(declaration)) {
      if ((declaration.propertyName ?? declaration.name).text !== BAG_HELPER) return false;
      const specifier = constantString(declaration.parent.parent.parent.moduleSpecifier);
      if (!specifier?.startsWith('.')) return false;
      return (
        path.posix.normalize(path.posix.join(path.posix.dirname(relativePath), specifier)) ===
        TRUST_POLICY_MODULE
      );
    }
    return (
      relativePath === TRUST_POLICY_MODULE &&
      (ts.isFunctionDeclaration(declaration) || ts.isVariableDeclaration(declaration)) &&
      declaration.name?.text === BAG_HELPER &&
      (hasExportModifier(declaration) || hasExportModifier(declaration.parent?.parent))
    );
  };

  // A call that hands the bag to a local helper the scanner follows (its parameter is then a bag
  // and every use of it is checked in turn).
  const isFollowedCall = (call, argument) => {
    const callee = unwrap(call.expression);
    if (!ts.isIdentifier(callee)) return false;
    const declaration = declarationOf(callee);
    let fn = null;
    if (declaration && ts.isFunctionDeclaration(declaration)) fn = declaration;
    else if (
      declaration &&
      isConstVariable(declaration) &&
      declaration.initializer &&
      (ts.isArrowFunction(declaration.initializer) ||
        ts.isFunctionExpression(declaration.initializer))
    ) {
      fn = declaration.initializer;
    }
    if (!fn || !callSitesOf(fn)) return false;
    const index = call.arguments.indexOf(argument);
    if (call.arguments.slice(0, index + 1).some((entry) => ts.isSpreadElement(entry))) return false;
    const parameter = fn.parameters[index];
    return Boolean(parameter && ts.isIdentifier(parameter.name) && !parameter.dotDotDotToken);
  };

  // --- rules ------------------------------------------------------------------------------------

  const checkName = (value) => {
    if (FORWARDED_NAME.test(value)) found.add('forwarded-header');
    if (TRUST_PROXY_SETTING.test(value)) found.add('trust-proxy');
    if (RAW_HEADER_NAMES.has(value)) found.add('raw-headers');
    if (RATE_LIMIT_MODULE.test(value)) found.add('rate-limit-import');
  };
  const checkHeaderRead = (argument) => {
    const names = argument ? resolveNames(argument) : null;
    if (names === null) found.add('computed-header');
    else names.forEach(checkName);
  };

  // Destructuring a bag: each property must be a constant (or a resolvable computed) name.
  const checkBagPattern = (pattern) => {
    if (!ts.isObjectBindingPattern(pattern)) {
      found.add('computed-header');
      return;
    }
    for (const element of pattern.elements) {
      if (element.dotDotDotToken) {
        found.add('computed-header');
        continue;
      }
      const name = element.propertyName ?? element.name;
      if (ts.isComputedPropertyName(name)) checkHeaderRead(name.expression);
      else if (ts.isIdentifier(name) || ts.isStringLiteral(name)) checkName(name.text);
      else found.add('computed-header');
    }
  };

  const isBagWrapper = (parent, child) => {
    if (
      ts.isParenthesizedExpression(parent) ||
      ts.isNonNullExpression(parent) ||
      ts.isAsExpression(parent) ||
      ts.isSatisfiesExpression(parent) ||
      ts.isTypeAssertionExpression(parent)
    ) {
      return true;
    }
    if (ts.isBinaryExpression(parent)) {
      const operator = parent.operatorToken.kind;
      if (
        operator === ts.SyntaxKind.BarBarToken ||
        operator === ts.SyntaxKind.QuestionQuestionToken
      ) {
        return true;
      }
      if (
        operator === ts.SyntaxKind.AmpersandAmpersandToken ||
        operator === ts.SyntaxKind.CommaToken
      ) {
        return parent.right === child;
      }
    }
    if (ts.isConditionalExpression(parent)) return parent.condition !== child;
    return false;
  };

  const isDeclarationName = (node) =>
    (ts.isVariableDeclaration(node.parent) ||
      ts.isParameter(node.parent) ||
      ts.isBindingElement(node.parent) ||
      ts.isFunctionDeclaration(node.parent)) &&
    node.parent.name === node;

  // How a bag (the outermost expression that is one) is used.
  const checkBagUse = (bag) => {
    const parent = bag.parent;
    if (ts.isPropertyAccessExpression(parent) && parent.expression === bag) {
      if (WHOLE_BAG_METHODS.has(parent.name.text) && isCallee(parent)) found.add('computed-header');
      else checkName(parent.name.text);
      return;
    }
    if (ts.isElementAccessExpression(parent) && parent.expression === bag) {
      if (!isAssignmentTarget(parent)) checkHeaderRead(parent.argumentExpression);
      return;
    }
    if (ts.isVariableDeclaration(parent) && parent.initializer === bag) {
      if (!ts.isIdentifier(parent.name)) checkBagPattern(parent.name);
      return;
    }
    if (ts.isBinaryExpression(parent)) {
      const operator = parent.operatorToken.kind;
      if (operator === ts.SyntaxKind.EqualsToken && parent.right === bag) {
        if (!ts.isIdentifier(unwrap(parent.left))) found.add('computed-header');
        return;
      }
      if (operator === ts.SyntaxKind.InKeyword && parent.right === bag) {
        checkHeaderRead(parent.left);
        return;
      }
      if (
        [
          ts.SyntaxKind.EqualsEqualsEqualsToken,
          ts.SyntaxKind.ExclamationEqualsEqualsToken,
          ts.SyntaxKind.EqualsEqualsToken,
          ts.SyntaxKind.ExclamationEqualsToken,
          ts.SyntaxKind.InstanceOfKeyword,
        ].includes(operator) ||
        (operator === ts.SyntaxKind.AmpersandAmpersandToken && parent.left === bag)
      ) {
        return;
      }
      found.add('computed-header');
      return;
    }
    if (
      ts.isPrefixUnaryExpression(parent) ||
      ts.isTypeOfExpression(parent) ||
      ts.isVoidExpression(parent) ||
      ts.isExpressionStatement(parent) ||
      ((ts.isIfStatement(parent) || ts.isWhileStatement(parent) || ts.isDoStatement(parent)) &&
        parent.expression === bag) ||
      (ts.isConditionalExpression(parent) && parent.condition === bag)
    ) {
      return;
    }
    if (ts.isCallExpression(parent) && parent.arguments.includes(bag)) {
      // Boolean(bag) only tests it, like !bag.
      if (
        ts.isIdentifier(unwrap(parent.expression)) &&
        unwrap(parent.expression).text === 'Boolean'
      ) {
        return;
      }
      if (isBagHelperCall(parent) && parent.arguments[0] === bag) return;
      if (isFollowedCall(parent, bag)) return;
    }
    found.add('computed-header');
  };

  // --- the walk ---------------------------------------------------------------------------------

  const visit = (node) => {
    const value = constantString(node);
    if (value !== null) checkName(value);
    if (ts.isRegularExpressionLiteral(node) && /x-forwarded|forwarded/i.test(node.text)) {
      found.add('forwarded-header');
    }
    if (
      (ts.isIdentifier(node) || ts.isPrivateIdentifier(node)) &&
      RAW_HEADER_NAMES.has(node.text)
    ) {
      found.add('raw-headers');
    }
    // x.headers[name], read, on any receiver (an outbound `headers[name] = value` is a plain
    // identifier and not a read).
    if (
      ts.isElementAccessExpression(node) &&
      ts.isPropertyAccessExpression(unwrap(node.expression)) &&
      unwrap(node.expression).name.text === 'headers' &&
      !isAssignmentTarget(node)
    ) {
      checkHeaderRead(node.argumentExpression);
    }
    // <request>.get(name) / <request>.header(name)
    if (
      ts.isCallExpression(node) &&
      ts.isPropertyAccessExpression(unwrap(node.expression)) &&
      HEADER_METHODS.has(unwrap(node.expression).name.text)
    ) {
      const receiver = unwrap(unwrap(node.expression).expression);
      const named = ts.isIdentifier(receiver) && REQUEST_NAMES.has(receiver.text);
      if (named || (isGateway && isRequest(receiver))) checkHeaderRead(node.arguments[0]);
    }
    if (isGateway) {
      // A bag, at its outermost expression, that is not the name it is declared under.
      if (
        ts.isExpression(node) &&
        !(ts.isIdentifier(node) && isDeclarationName(node)) &&
        !(node.parent && isBagWrapper(node.parent, node) && isBag(node.parent)) &&
        isBag(node)
      ) {
        checkBagUse(node);
      }
      // { headers } in an object literal, holding a bag: the whole bag travels on.
      if (ts.isShorthandPropertyAssignment(node) && bagSymbol(symbolOf(node))) {
        found.add('computed-header');
      }
      // const { headers: { authorization } } = req
      if (
        ts.isObjectBindingPattern(node) &&
        patternIsBag(node) &&
        !ts.isVariableDeclaration(node.parent)
      ) {
        checkBagPattern(node);
      }
    }
    ts.forEachChild(node, visit);
  };
  visit(file);
  return [...found].sort();
};

/**
 * A scanner over a set of sources ({ relative path: text }), parsed into one program so each
 * identifier resolves to its real binding. Returns a function scanning one of them.
 */
export const createTrustPolicyScanner = (sources) => {
  const texts = new Map(Object.entries(sources));
  const relative = (fileName) =>
    fileName.startsWith(ROOT) ? fileName.slice(ROOT.length) : fileName;
  const host = {
    getSourceFile: (fileName, languageVersion) => {
      const name = relative(fileName);
      const text = texts.get(name);
      return text === undefined
        ? undefined
        : ts.createSourceFile(fileName, text, languageVersion, true, scriptKind(name));
    },
    getDefaultLibFileName: () => `${ROOT}lib.d.ts`,
    writeFile: () => {},
    getCurrentDirectory: () => ROOT,
    getCanonicalFileName: (fileName) => fileName,
    useCaseSensitiveFileNames: () => true,
    getNewLine: () => '\n',
    fileExists: (fileName) => texts.has(relative(fileName)),
    readFile: (fileName) => texts.get(relative(fileName)),
  };
  const program = ts.createProgram(
    [...texts.keys()].map((name) => `${ROOT}${name}`),
    COMPILER_OPTIONS,
    host
  );
  const checker = program.getTypeChecker();
  return (name) => {
    const file = program.getSourceFile(`${ROOT}${name}`);
    if (!file) throw new Error(`not in the scanned program: ${name}`);
    return scanSourceFile(file, name, checker);
  };
};

/** The trust-policy rules one source text breaks (scanned alone). */
export const scanTrustPolicy = (source, fileName = 'src/server/fixture.js') =>
  createTrustPolicyScanner({ [fileName]: source })(fileName);
