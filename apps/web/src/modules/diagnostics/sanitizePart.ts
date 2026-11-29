// Named imports: only the schema ships, never the test cases beside it.
import {
  apiErrorCodes,
  errorCodes,
  events,
  fieldTypes,
  formats,
  parts,
  playbackFailureReasons,
  routes,
} from '../../platform/velvet/fixtures/problem-report-schema.json';
import { redactField } from './redact';

/**
 * A report part as it is sent, exactly as Core's SanitizeJSONPart checks it against
 * the shared part schema (fixtures/problem-report-schema.json, generated from Core's schema.go).
 * Every value a part may hold is typed: a string is one of an enum or in a format (and no
 * redaction rule, the server's own names included, would change it), a number is bounded and only
 * where the schema has one. Nothing is free text and nothing is rewritten: a value the schema
 * does not hold is dropped and counted. The recent logs are event codes from the closed list with
 * only their own typed fields. The fixture's cases hold both sides to the same output.
 */

export interface SchemaNode {
  type: string;
  format?: string;
  enum?: readonly string[];
  list?: string;
  fallback?: string;
  minimum?: number;
  maximum?: number;
  fields?: Readonly<Record<string, SchemaNode>>;
  required?: readonly string[];
  check?: string;
  items?: SchemaNode;
  maxItems?: number;
  anyOf?: readonly SchemaNode[];
}

export interface SchemaEvent {
  source: string;
  level: string;
  /** Each field's type, a fieldTypes name. */
  fields: Readonly<Record<string, string>>;
}

export const PART_SCHEMAS = parts as unknown as Readonly<Record<string, SchemaNode>>;
export const EVENTS = events as unknown as Readonly<Record<string, SchemaEvent>>;
const FIELD_TYPES = fieldTypes as unknown as Readonly<Record<string, SchemaNode>>;
const ERROR_CODES = errorCodes as unknown as Readonly<Record<string, SchemaNode>>;
const FORMATS = new Map(
  Object.entries(formats as Record<string, string>).map(([name, pattern]) => [
    name,
    new RegExp(pattern),
  ])
);

// The closed lists a part is checked against (the ones a client needs).
const LISTS: Readonly<Record<string, ReadonlySet<string>>> = {
  apiErrorCodes: new Set(apiErrorCodes),
  playbackFailureReasons: new Set(playbackFailureReasons),
};

// Core's own routes, by pattern with its parameter names left out, as Core's RouteSet.
const routeKey = (pattern: string): string => pattern.replace(/\{[^{}/]*\}/g, '{}');
const ROUTES = new Map(routes.map((route) => [routeKey(route), route]));

/** route as Core writes it, when it is one of Core's own routes; else null (as Core's Canonical). */
export function canonicalRoute(route: string): string | null {
  return validFormat('routePattern', route) ? (ROUTES.get(routeKey(route.trim())) ?? null) : null;
}

/** Whether value is in format (the pattern alone). */
export const validFormat = (format: string, value: string): boolean =>
  FORMATS.get(format)?.test(value) ?? false;

const MAX_JSON_DEPTH = 8;
// The backstop: an integer of 2^24 or more is an address's shape (as Core's numberCeiling).
const NUMBER_CEILING = 2 ** 24;
const MAX_OBJECT_KEYS = 200;

/** A part the schema cannot hold at all (too many items or fields): Core refuses it. */
export class InvalidPartError extends Error {}

export interface SanitizedPart {
  value: unknown;
  redactions: number;
  sessionIds: string[];
  requestIds: string[];
}

const DROP = Symbol('drop');
type Cleaned = unknown;

interface WalkerState {
  dropped: number;
  sessionIds: string[];
  requestIds: string[];
}

const dependent = (node: SchemaNode | undefined): boolean =>
  node?.type === 'eventFields' || node?.type === 'errorCode';

const within = (node: SchemaNode, value: number): boolean =>
  (node.minimum === undefined || value >= node.minimum) &&
  (node.maximum === undefined || value <= node.maximum);

const isObject = (value: unknown): value is Record<string, unknown> =>
  typeof value === 'object' && value !== null && !Array.isArray(value);

/** Cleans part (one of device, logs, errors, playback) for sending. */
export function sanitizePart(
  part: string,
  value: unknown,
  serverHosts: readonly string[] = []
): SanitizedPart {
  const schema = PART_SCHEMAS[part];
  if (!schema) throw new InvalidPartError(part);
  let state: WalkerState = { dropped: 0, sessionIds: [], requestIds: [] };
  const drop = (): typeof DROP => {
    state.dropped++;
    return DROP;
  };

  const validString = (node: SchemaNode, key: string, text: string): boolean => {
    if (node.enum) return node.enum.includes(text);
    if (node.list)
      return LISTS[node.list]?.has(text) || (!!node.fallback && text === node.fallback);
    if (!node.format || !validFormat(node.format, text)) return false;
    if (
      node.format !== 'routePattern' &&
      redactField(text, serverHosts, { versionPath: node.format === 'version' }).text !== text
    )
      return false;
    if (node.format === 'uuid' && key === 'sessionId') state.sessionIds.push(text);
    else if (node.format === 'requestId') state.requestIds.push(text);
    return true;
  };

  const object = (
    node: SchemaNode,
    item: Record<string, unknown>,
    depth: number
  ): Cleaned | typeof DROP => {
    const names = Object.keys(item);
    if (names.length > MAX_OBJECT_KEYS) throw new InvalidPartError('too many fields');
    const fields = node.fields ?? {};
    // Independent fields first, each group in name order (as Core).
    names.sort((left, right) => {
      const a = dependent(fields[left]);
      const b = dependent(fields[right]);
      if (a !== b) return a ? 1 : -1;
      return left < right ? -1 : left > right ? 1 : 0;
    });
    const cleaned: Record<string, unknown> = {};
    for (const name of names) {
      const field = Object.prototype.hasOwnProperty.call(fields, name) ? fields[name] : undefined;
      if (!field) {
        // Not this object's field: the name could itself be a value.
        state.dropped++;
        continue;
      }
      const next = walk(field, item[name], name, depth + 1, cleaned);
      if (next !== DROP) cleaned[name] = next;
    }
    for (const name of node.required ?? []) {
      if (!(name in cleaned)) return drop();
    }
    if (node.check === 'event') {
      const event = EVENTS[cleaned.event as string];
      if (cleaned.source !== event.source || cleaned.level !== event.level) return drop();
    }
    return cleaned;
  };

  const walk = (
    node: SchemaNode,
    item: unknown,
    key: string,
    depth: number,
    siblings: Record<string, unknown> | null
  ): Cleaned | typeof DROP => {
    if (depth > MAX_JSON_DEPTH) throw new InvalidPartError('nested too deeply');
    switch (node.type) {
      case 'object':
        return isObject(item) ? object(node, item, depth) : drop();
      case 'array': {
        if (!Array.isArray(item)) return drop();
        if (item.length > (node.maxItems ?? 0))
          throw new InvalidPartError(`more than ${node.maxItems} items`);
        const cleaned: unknown[] = [];
        for (const entry of item) {
          const next = walk(node.items!, entry, '', depth + 1, null);
          if (next !== DROP) cleaned.push(next);
        }
        return cleaned;
      }
      case 'anyOf':
        for (const alternative of node.anyOf ?? []) {
          const saved = state;
          state = {
            dropped: saved.dropped,
            sessionIds: [...saved.sessionIds],
            requestIds: [...saved.requestIds],
          };
          const next = walk(alternative, item, key, depth, siblings);
          if (next !== DROP) return next;
          state = saved;
        }
        return drop();
      case 'eventFields': {
        const event = Object.prototype.hasOwnProperty.call(EVENTS, siblings?.event as string)
          ? EVENTS[siblings!.event as string]
          : undefined;
        if (!event || !isObject(item)) return drop();
        const fields: Record<string, SchemaNode> = {};
        for (const [field, kind] of Object.entries(event.fields)) fields[field] = FIELD_TYPES[kind];
        return object({ type: 'object', fields }, item, depth);
      }
      case 'errorCode': {
        const source = siblings?.source as string;
        const codes = Object.prototype.hasOwnProperty.call(ERROR_CODES, source)
          ? ERROR_CODES[source]
          : undefined;
        return codes ? walk(codes, item, key, depth, siblings) : drop();
      }
      case 'string': {
        if (typeof item !== 'string') return drop();
        if (node.list && node.fallback && item !== node.fallback && !LISTS[node.list]?.has(item)) {
          // A code not on its closed list is "other", whatever it said.
          state.dropped++;
          return node.fallback;
        }
        if (!validString(node, key, item)) return drop();
        if (node.format === 'routePattern') return canonicalRoute(item) ?? drop();
        return item;
      }
      case 'integer':
        // Any finite, mathematically integral value in bounds (1000, 1000.0, 1e3 all parse to
        // 1000), never one of an address's size.
        return typeof item === 'number' &&
          Number.isInteger(item) &&
          within(node, item) &&
          Math.abs(item) < NUMBER_CEILING
          ? item
          : drop();
      case 'number':
        return typeof item === 'number' && Number.isFinite(item) && within(node, item)
          ? item
          : drop();
      case 'boolean':
        return typeof item === 'boolean' ? item : drop();
      default:
        return drop();
    }
  };

  if (!isObject(value)) throw new InvalidPartError('not an object');
  const cleaned = walk(schema, value, '', 0, null);
  return {
    value: cleaned === DROP ? {} : cleaned,
    redactions: state.dropped,
    sessionIds: [...new Set(state.sessionIds)].sort(),
    requestIds: [...new Set(state.requestIds)].sort(),
  };
}
