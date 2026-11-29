import { describe, expect, it } from 'vitest';
import { hostForms, punycodeDecode, punycodeEncode } from '../idn';

// As Core's TestPunycodeMatchesKnownLabels.
describe('punycode', () => {
  it.each([
    ['рф', 'p1ai'],
    ['пример', 'e1afmkfd'],
    ['café', 'caf-dma'],
    ['bücher', 'bcher-kva'],
    ['домашний', '80ahnemhe6f'],
    ['ñandú', 'and-6ma2c'],
  ])('%s is %s', (unicode, ascii) => {
    expect(punycodeEncode(unicode)).toBe(ascii);
    expect(punycodeDecode(ascii)).toBe(unicode);
  });

  it('gives both forms of a host', () => {
    expect(hostForms('пример.рф')).toEqual(['пример.рф', 'xn--e1afmkfd.xn--p1ai']);
  });
});
