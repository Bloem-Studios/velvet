import { describe, expect, it } from 'vitest';
import fixture from '../../../platform/velvet/fixtures/problem-report-redaction-cases.json';
import schema from '../../../platform/velvet/fixtures/problem-report-schema.json';
import {
  CODE_RECEIVER_LABELS,
  FILE_EXTENSION_LABELS,
  GENERIC_TOP_LEVEL_DOMAINS,
  redactText,
  validServerName,
} from '../redact';
import { InvalidPartError, sanitizePart } from '../sanitizePart';

interface RedactionCase {
  name: string;
  input: string;
  serverHosts?: string[];
  expected: string;
  redactions: number;
}

// The shared leak corpus: Core runs the same cases in internal/problemreports.
describe('problem report redaction matches the shared fixture corpus', () => {
  const cases = fixture.cases as RedactionCase[];

  it('reads the corpus', () => {
    expect(cases.length).toBeGreaterThanOrEqual(20);
  });

  it.each(cases.map((item) => [item.name, item] as const))('%s', (_name, item) => {
    const result = redactText(item.input, item.serverHosts ?? []);
    expect(result.text).toBe(item.expected);
    expect(result.redactions).toBe(item.redactions);
    // Idempotent: the server's second pass over clean client text removes nothing.
    expect(redactText(result.text, item.serverHosts ?? [])).toEqual({
      text: result.text,
      redactions: 0,
    });
  });
});

describe('every secret kind the design names is stripped', () => {
  const secrets: Record<string, string> = {
    token: 'Authorization: Bearer s3cr3tT0kenValue99',
    jwt: 'eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiJ4In0.Zm9vYmFyYmF6',
    cookie: 'Cookie: velvet.sid=c00kieValue',
    credentialedUrl: 'https://alice:hunter2@host.example.com/x',
    queryString: '/api/v1/x?token=q1q2q3',
    pin: 'pin 987654',
    email: 'someone@example.org',
    hostname: 'nas.lan',
    ipv4: '203.0.113.9',
    ipv6: '2001:db8:85a3:0:0:8a2e:370:7334',
  };
  const forbidden = [
    's3cr3tT0kenValue99',
    'eyJhbGciOiJIUzI1NiJ9',
    'c00kieValue',
    'hunter2',
    'alice',
    'host.example.com',
    'q1q2q3',
    '987654',
    'someone@example.org',
    'nas.lan',
    '203.0.113.9',
    '2001:db8',
  ];

  it.each(Object.entries(secrets))('%s', (_kind, secret) => {
    const result = redactText(`before ${secret} after`);
    expect(result.redactions).toBeGreaterThan(0);
    for (const value of forbidden) expect(result.text).not.toContain(value);
  });
});

// The redactor never takes quadratic time on rejected names (as Core's
// TestRejectedMatchesKeepRedactionLinear).
describe('redaction stays linear', () => {
  it('reads 72 KB of file names quickly', () => {
    const text = 'a.txt '.repeat(12_000);
    const started = performance.now();
    expect(redactText(text)).toEqual({ text, redactions: 0 });
    expect(performance.now() - started).toBeLessThan(3_000);
  });
});

interface SchemaCase {
  name: string;
  part: string;
  input: unknown;
  expected: unknown;
  redactions: number;
  sessionIds: string[];
  requestIds: string[];
  serverHosts?: string[];
}

// Parts as clients could send them, held to exactly what Core's SanitizeJSONPart makes of them.
describe('part sanitizing matches the shared schema cases', () => {
  const cases = schema.cases as SchemaCase[];

  it('holds the same hostname lists as Core, and every case', () => {
    expect(GENERIC_TOP_LEVEL_DOMAINS).toEqual(fixture.genericTopLevelDomains);
    expect(FILE_EXTENSION_LABELS).toEqual(fixture.fileExtensionLabels);
    expect(CODE_RECEIVER_LABELS).toEqual(fixture.codeReceiverLabels);
    expect(cases.length).toBeGreaterThanOrEqual(10);
  });

  it.each(cases.map((item) => [item.name, item] as const))('%s', (_name, item) => {
    const result = sanitizePart(item.part, item.input, item.serverHosts ?? []);
    expect(result.value).toEqual(item.expected);
    expect(result.redactions).toBe(item.redactions);
    expect(result.sessionIds).toEqual(item.sessionIds);
    expect(result.requestIds).toEqual(item.requestIds);
    const again = sanitizePart(item.part, result.value, item.serverHosts ?? []);
    expect(again.value).toEqual(result.value);
    expect(again.redactions).toBe(0);
  });

  it('refuses what the schema cannot hold at all', () => {
    expect(() => sanitizePart('errors', { entries: new Array(51).fill({}) })).toThrow(
      InvalidPartError
    );
    expect(() => sanitizePart('screenshot', {})).toThrow(InvalidPartError);
    expect(() => sanitizePart('logs', ['entries'])).toThrow(InvalidPartError);
  });
});

// Names a server could have that appear in text: every dotted or bare word and run of its labels.
const hostCandidates = (text: string): string[] =>
  (text.match(/[A-Za-z0-9][A-Za-z0-9.-]*/g) ?? []).flatMap((word) => {
    const labels = word.replace(/^[.-]+|[.-]+$/g, '').split('.');
    const runs: string[] = [];
    for (let start = 0; start < labels.length; start++)
      for (let end = start + 1; end <= labels.length; end++)
        runs.push(labels.slice(start, end).join('.'));
    return runs;
  });

const PLACEHOLDER_WORDS = new Set([
  'token',
  'secret',
  'email',
  'host',
  'server',
  'resource',
  'redacted',
]);
const revealedWords = (text: string): Set<string> =>
  new Set(
    (text.match(/[A-Za-z0-9]+/g) ?? [])
      .map((word) => word.toLowerCase())
      .filter((word) => !PLACEHOLDER_WORDS.has(word))
  );

describe('server names', () => {
  // As Core's TestKnowingServerNamesNeverRedactsLess.
  it('never redact less when more of them are known', () => {
    for (const item of fixture.cases as RedactionCase[]) {
      const hosts = item.serverHosts ?? [];
      const hidden = revealedWords(redactText(item.input, hosts).text);
      for (const host of hostCandidates(item.input)) {
        const shown = revealedWords(redactText(item.input, [host, ...hosts]).text);
        for (const word of shown)
          expect(hidden.has(word), `${item.name}: ${host} reveals ${word}`).toBe(true);
      }
    }
  });

  it('are held to DNS limits', () => {
    expect(validServerName('Velvet.Test:8443')).toBe('velvet.test');
    expect(validServerName('[fe80::1]')).toBe('fe80::1');
    expect(validServerName(`${'a'.repeat(64)}.example`)).toBeNull();
    expect(validServerName(`${'a.'.repeat(130)}b`)).toBeNull();
    expect(validServerName('bad_name')).toBeNull();
    expect(validServerName('[server]')).toBeNull();
  });
});
