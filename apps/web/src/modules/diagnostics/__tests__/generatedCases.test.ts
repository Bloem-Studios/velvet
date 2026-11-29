import { createHash } from 'node:crypto';
import { describe, expect, it } from 'vitest';
import fixture from '../../../platform/velvet/fixtures/problem-report-redaction-cases.json';
import { hostForms } from '../idn';
import { normalizeText, redactText } from '../redact';

/**
 * The generated property corpus: exactly the description lines Core's
 * generated_cases_test.go generates, step for step from the same seed, so both sides assert that
 * no secret survives and that every output is the same (the digest the shared fixture records).
 */

interface GeneratedCase {
  line: string;
  forbidden: string[];
  hosts: string[];
}

class Xorshift {
  constructor(private state: number) {}
  next(): number {
    let x = this.state;
    x = (x ^ (x << 13)) >>> 0;
    x = (x ^ (x >>> 17)) >>> 0;
    x = (x ^ (x << 5)) >>> 0;
    this.state = x;
    return x;
  }
  below(n: number): number {
    return this.next() % n;
  }
  pick<T>(values: readonly T[]): T {
    return values[this.below(values.length)];
  }
  word(alphabet: string, least: number, most: number): string {
    const length = least + this.below(most - least + 1);
    let output = '';
    for (let index = 0; index < length; index++) output += alphabet[this.below(alphabet.length)];
    return output;
  }
}

const LOWER = 'abcdefghijkmnpqrstuvwxyz';
const ALNUM = 'abcdefghijkmnpqrstuvwxyzABCDEFGHJKLMNPQRSTUVWXYZ23456789';
const HEX = '0123456789abcdef';
const HOST_SUFFIXES = [
  'com',
  'net',
  'org',
  'local',
  'lan',
  'home',
  'homelab',
  'internal',
  'example',
  'test',
  'name',
  'io',
  'de',
  'uk',
  'dev',
  'cloud',
  'рф',
  'xn--p1ai',
];
const UNICODE_WORDS = ['café', 'домашний', 'ñandú', 'zürich'];
const TEMPLATES = [
  '%s',
  'It stopped after %s',
  'I tried %s twice and nothing played',
  '%s - then the video froze',
  'Steps: open %s, press play',
];
// Default-ignorable characters a pasted text may hide in a word.
const FORMAT_CHARACTERS = ['\u00ad', '\u200e', '\u034f', '\u2066'];

const fill = (template: string, ...values: string[]): string =>
  values.reduce((text, value) => text.replace('%s', () => value), template);

const utf8 = new TextEncoder();

/** Every byte but A-Z a-z 0-9 - _ . ~ percent-encoded (as Core's generatedPercentEncode). */
const percentEncode = (text: string): string =>
  Array.from(utf8.encode(text), (byte) => {
    const character = String.fromCharCode(byte);
    return /[A-Za-z0-9\-_.~]/.test(character)
      ? character
      : `%${byte.toString(16).toUpperCase().padStart(2, '0')}`;
  }).join('');

/** Escaped as a JSON writer that escapes slashes and every non-ASCII character. */
const jsonEscape = (text: string): string =>
  Array.from(text, (character) => {
    if (character === '\\' || character === '"' || character === '/') return `\\${character}`;
    if (character.codePointAt(0)! < 0x80) return character;
    let units = '';
    for (let index = 0; index < character.length; index++)
      units += `\\u${character.charCodeAt(index).toString(16).padStart(4, '0')}`;
    return units;
  }).join('');

/** Printable ASCII in its fullwidth form, a space as an ideographic space. */
const fullwidth = (text: string): string =>
  Array.from(text, (character) => {
    const point = character.codePointAt(0)!;
    if (point >= 0x21 && point <= 0x7e) return String.fromCodePoint(0xff01 + point - 0x21);
    if (point === 0x20) return String.fromCodePoint(0x3000);
    return character;
  }).join('');

/** A format character after every second character (as Core's generatedFormatted). */
const formatted = (text: string): string =>
  Array.from(text, (character, index) =>
    index % 2 === 1
      ? character + FORMAT_CHARACTERS[Math.floor(index / 2) % FORMAT_CHARACTERS.length]
      : character
  ).join('');

function host(random: Xorshift): [string, string[]] {
  let first = random.word(LOWER, 6, 10);
  if (random.below(4) === 0) first = random.pick(UNICODE_WORDS) + random.word(LOWER, 3, 5);
  const labels = [first];
  if (random.below(2) === 0) labels.push(random.word(LOWER, 3, 6));
  labels.push(random.pick(HOST_SUFFIXES));
  let name = labels.join('.');
  const secret = [first];
  if (random.below(5) === 0) {
    const forms = hostForms(name);
    if (forms && forms.length === 2) {
      name = forms[1];
      secret.push(name.split('.')[0]);
    }
  }
  switch (random.below(3)) {
    case 1:
      name = name.toUpperCase();
      break;
    case 2: {
      const initial = String.fromCodePoint(name.codePointAt(0)!);
      name = initial.toUpperCase() + name.slice(initial.length);
      break;
    }
  }
  switch (random.below(4)) {
    case 0:
      name += '.';
      break;
    case 1:
      name += ':8443';
      break;
  }
  return [name, secret];
}

function fragment(random: Xorshift): GeneratedCase {
  let text: string;
  let forbidden: string[];
  let hosts: string[] = [];
  let splittable = true;
  switch (random.below(9)) {
    case 0: {
      const value = random.word(ALNUM, 10, 16);
      text = fill(
        random.pick([
          'password=%s',
          'pass: %s',
          'pwd=%s',
          'secret = %s',
          'api_key=%s',
          'db_password=%s',
          'PG_PASSWORD=%s',
        ]),
        value
      );
      forbidden = [value];
      break;
    }
    case 1: {
      const value = random.word(ALNUM, 16, 24);
      text = fill(
        random.pick([
          'token=%s',
          'access_token=%s',
          'Authorization: Bearer %s',
          'bearer %s',
          'session_token: %s',
        ]),
        value
      );
      forbidden = [value];
      break;
    }
    case 2: {
      const a = 1 + random.below(223);
      const b = random.below(256);
      const c = random.below(256);
      const d = random.below(256);
      let address = `${a}.${b}.${c}.${d}`;
      const value = a * 16777216 + b * 65536 + c * 256 + d;
      // inet_aton forms: the whole address as one decimal or hex number.
      switch (random.below(3)) {
        case 1:
          address = String(value);
          break;
        case 2:
          address = `0x${value.toString(16).padStart(8, '0')}`;
          break;
      }
      text = fill(random.pick(['from %s', '%s:8443', 'connect %s failed', 'http://%s/x']), address);
      forbidden = [address];
      break;
    }
    case 3: {
      const groups: string[] = [];
      for (let index = 0; index < 8; index++) {
        let group = random.word(HEX, 1, 4);
        if (random.below(2) === 0) group = group.toUpperCase();
        groups.push(group);
      }
      const address = groups.join(':');
      text = fill(random.pick(['peer %s', '[%s]:443', 'addr=%s']), address);
      forbidden = [address];
      break;
    }
    case 4: {
      const [name, secret] = host(random);
      text = fill(
        random.pick([
          'GET https://%s/api failed',
          'connect to %s',
          'host=%s',
          '%s timed out',
          'see %s',
        ]),
        name
      );
      forbidden = secret;
      if (random.below(4) === 0) hosts = [name];
      break;
    }
    case 5: {
      const prefix = random.pick([
        '/Users/',
        '/users/',
        '/USERS/',
        '/home/',
        '/HOME/',
        '/Home/',
        'C:\\Users\\',
        'c:\\users\\',
        'C:\\USERS\\',
        'D:\\Documents and Settings\\',
      ]);
      const user = random.word(LOWER, 1, 1) + random.word(ALNUM, 4, 9);
      const separator = prefix.includes('\\') ? '\\' : '/';
      const suffix = random.pick(['movie.mp4', `Downloads${separator}a.txt`, '']);
      let path = prefix + user;
      if (suffix !== '') path += separator + suffix;
      text = fill(random.pick(['open %s failed', 'file %s', '%s: ERROR EIO']), path);
      forbidden = [user];
      break;
    }
    case 6: {
      const server = random.word(LOWER, 4, 8);
      const share = random.word(LOWER, 4, 8);
      const user = random.word(LOWER, 1, 1) + random.word(ALNUM, 4, 8);
      const path = `\\\\${server}\\${share}\\${user}\\file.txt`;
      text = fill(
        random.pick([
          'copy %s failed',
          '%s',
          'open "%s"',
          'C:\\tmp\\x %s',
          '\\\\backup\\data\\file.txt %s',
        ]),
        path
      );
      forbidden = [server, share, user];
      break;
    }
    case 7: {
      // User info without a scheme, with its host.
      const user = random.word(LOWER, 4, 8);
      const password = random.word(ALNUM, 6, 12);
      const [name, secret] = host(random);
      text = fill(random.pick(['rsync %s:%s@%s', 'ssh %s:%s@%s failed']), user, password, name);
      forbidden = [user, password, ...secret];
      // Split, the name would be a word and the password another.
      splittable = false;
      break;
    }
    default: {
      const local = random.word(LOWER, 5, 9);
      const [rawName, secret] = host(random);
      let name = rawName.split(':')[0];
      if (name.endsWith('.')) name = name.slice(0, -1);
      text = fill(random.pick(['mail %s@%s', 'from: %s@%s', '<%s@%s>']), local, name);
      forbidden = [local, ...secret];
    }
  }
  const encoding = random.below(9);
  if ((encoding >= 1 && encoding <= 4) || (encoding === 5 && !splittable)) {
    for (let layer = 0; layer < Math.max(1, encoding % 5); layer++) text = percentEncode(text);
  } else if (encoding === 5) {
    // Split across whitespace: the key encoded, the value after a space.
    const cut = text.search(/[=:]/);
    text =
      cut >= 0
        ? `${percentEncode(text.slice(0, cut + 1))} ${text.slice(cut + 1).replace(/^ +/, '')}`
        : percentEncode(text);
  } else if (encoding === 6) {
    text = jsonEscape(text);
  } else if (encoding === 7) {
    text = fullwidth(text);
  } else if (encoding === 8) {
    text = formatted(text);
  }
  return { line: text, forbidden, hosts };
}

function generatedCase(random: Xorshift): GeneratedCase {
  const item = fragment(random);
  if (random.below(3) === 0) {
    const second = fragment(random);
    item.line += ` ${second.line}`;
    item.forbidden.push(...second.forbidden);
    item.hosts.push(...second.hosts);
  }
  item.line = fill(random.pick(TEMPLATES), item.line);
  return item;
}

describe('the generated property corpus', () => {
  it('keeps no generated secret, in any encoding, and makes the same output as Core', () => {
    const { seed, count, digest } = fixture.generatedCases;
    expect(count).toBeGreaterThanOrEqual(1000);
    const random = new Xorshift(seed);
    const hash = createHash('sha256');
    const leaks: string[] = [];
    for (let index = 0; index < count; index++) {
      const item = generatedCase(random);
      const output = redactText(item.line, item.hosts).text;
      hash.update(`${output}\n`);
      const seen = normalizeText(output).toLowerCase();
      for (const secret of item.forbidden)
        if (seen.includes(normalizeText(secret).toLowerCase()))
          leaks.push(`case ${index}: ${secret} survives in ${output}`);
      expect(redactText(output, item.hosts).text, `case ${index} is not idempotent`).toBe(output);
    }
    expect(leaks.slice(0, 20)).toEqual([]);
    expect(hash.digest('hex')).toBe(digest);
  });
});
