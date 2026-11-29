/**
 * Punycode (RFC 3492) for host labels, so a server named in Unicode is also
 * recognized in its ASCII form and the reverse. The same codec, step for step, as Core's
 * internal/problemreports/idn.go.
 */

const BASE = 36;
const T_MIN = 1;
const T_MAX = 26;
const SKEW = 38;
const DAMP = 700;
const INITIAL_BIAS = 72;
const INITIAL_N = 128;
const MAX_VALUE = 2 ** 30;

const adapt = (delta: number, points: number, first: boolean): number => {
  delta = first ? Math.floor(delta / DAMP) : Math.floor(delta / 2);
  delta += Math.floor(delta / points);
  let k = 0;
  while (delta > Math.floor(((BASE - T_MIN) * T_MAX) / 2)) {
    delta = Math.floor(delta / (BASE - T_MIN));
    k += BASE;
  }
  return k + Math.floor(((BASE - T_MIN + 1) * delta) / (delta + SKEW));
};

const threshold = (k: number, bias: number): number =>
  k <= bias ? T_MIN : k >= bias + T_MAX ? T_MAX : k - bias;

const digit = (value: number): string =>
  String.fromCharCode(value < 26 ? 97 + value : 48 + value - 26);

/** Encodes a label's code points (without the xn-- prefix), or null. */
export function punycodeEncode(label: string): string | null {
  const input = Array.from(label, (character) => character.codePointAt(0)!);
  let output = input
    .filter((point) => point < 0x80)
    .map((point) => String.fromCharCode(point))
    .join('');
  const basic = output.length;
  let handled = basic;
  if (basic > 0) output += '-';
  let n = INITIAL_N;
  let delta = 0;
  let bias = INITIAL_BIAS;
  while (handled < input.length) {
    let next = MAX_VALUE;
    for (const point of input) if (point >= n && point < next) next = point;
    if (next - n > Math.floor((MAX_VALUE - delta) / (handled + 1))) return null;
    delta += (next - n) * (handled + 1);
    n = next;
    for (const point of input) {
      if (point < n) {
        delta++;
        if (delta >= MAX_VALUE) return null;
      }
      if (point !== n) continue;
      let q = delta;
      for (let k = BASE; ; k += BASE) {
        const t = threshold(k, bias);
        if (q < t) break;
        output += digit(t + ((q - t) % (BASE - t)));
        q = Math.floor((q - t) / (BASE - t));
      }
      output += digit(q);
      bias = adapt(delta, handled + 1, handled === basic);
      delta = 0;
      handled++;
    }
    delta++;
    n++;
  }
  return output;
}

/** Decodes a label's punycode (without the xn-- prefix), or null. */
export function punycodeDecode(encoded: string): string | null {
  const output: number[] = [];
  let position = 0;
  const last = encoded.lastIndexOf('-');
  if (last >= 0) {
    for (let index = 0; index < last; index++) {
      const point = encoded.charCodeAt(index);
      if (point >= 0x80) return null;
      output.push(point);
    }
    position = last + 1;
  }
  let n = INITIAL_N;
  let index = 0;
  let bias = INITIAL_BIAS;
  while (position < encoded.length) {
    const old = index;
    let weight = 1;
    for (let k = BASE; ; k += BASE) {
      if (position >= encoded.length) return null;
      const code = encoded.charCodeAt(position++);
      let value: number;
      if (code >= 48 && code <= 57) value = code - 48 + 26;
      else if (code >= 97 && code <= 122) value = code - 97;
      else if (code >= 65 && code <= 90) value = code - 65;
      else return null;
      if (value > Math.floor((MAX_VALUE - index) / weight)) return null;
      index += value * weight;
      const t = threshold(k, bias);
      if (value < t) break;
      if (weight > Math.floor(MAX_VALUE / (BASE - t))) return null;
      weight *= BASE - t;
    }
    const points = output.length + 1;
    bias = adapt(index - old, points, old === 0);
    if (Math.floor(index / points) > MAX_VALUE - n) return null;
    n += Math.floor(index / points);
    index %= points;
    if (n > 0x10ffff || (n >= 0xd800 && n <= 0xdfff)) return null;
    output.splice(index, 0, n);
    index++;
  }
  return String.fromCodePoint(...output);
}

const isAscii = (text: string): boolean =>
  Array.from(text).every((character) => character.codePointAt(0)! < 0x80);

/**
 * A host name's Unicode and ASCII (punycode) forms, both lower case, or just the one when they
 * are the same; null when a label does not convert (as Core's hostForms).
 */
export function hostForms(name: string): string[] | null {
  const ascii: string[] = [];
  const unicode: string[] = [];
  for (const label of name.split('.')) {
    if (label.startsWith('xn--')) {
      const decoded = punycodeDecode(label.slice(4));
      if (decoded === null) return null;
      ascii.push(label);
      unicode.push(decoded);
    } else if (isAscii(label)) {
      ascii.push(label);
      unicode.push(label);
    } else {
      const encoded = punycodeEncode(label);
      if (encoded === null) return null;
      ascii.push(`xn--${encoded}`);
      unicode.push(label);
    }
  }
  const first = unicode.join('.');
  const second = ascii.join('.');
  return first === second ? [first] : [first, second];
}
