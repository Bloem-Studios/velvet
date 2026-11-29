import { describe, expect, it } from 'vitest';

import { reconcilePlaceholders } from './translate-lingui-locales.mjs';

describe('reconcilePlaceholders', () => {
  it('keeps translations whose ICU arguments already match', () => {
    expect(reconcilePlaceholders('Play {title}', 'Reproducir {title}')).toBe('Reproducir {title}');
  });

  it('restores translated argument names, including non-Latin names', () => {
    expect(reconcilePlaceholders('Play {title}', 'Reproducir {título}')).toBe('Reproducir {title}');
    expect(reconcilePlaceholders('No results for “{query}”', '「{クエリ}」の結果はありません')).toBe(
      '「{query}」の結果はありません'
    );
  });

  it('restores names in order when the translation keeps the argument order', () => {
    expect(
      reconcilePlaceholders('Select {source} artwork {number}', 'Sélectionnez {source} œuvre {numéro}')
    ).toBe('Sélectionnez {source} œuvre {number}');
  });

  it('keeps plural argument names and branches intact', () => {
    expect(
      reconcilePlaceholders(
        '{count, plural, one {# scene} other {# scenes}}',
        '{cuenta, plural, one {# escena} other {# escenas}}'
      )
    ).toBe('{count, plural, one {# escena} other {# escenas}}');
  });

  it('rejects translations that drop or add arguments or JSX tags', () => {
    expect(reconcilePlaceholders('Play {title}', 'Reproducir')).toBeNull();
    expect(reconcilePlaceholders('Open <0>settings</0>', 'Abrir ajustes')).toBeNull();
  });
});
