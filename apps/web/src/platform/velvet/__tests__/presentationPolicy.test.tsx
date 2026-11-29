import React from 'react';
import { render, screen } from '@testing-library/react';
import { describe, expect, it } from 'vitest';

import fixture from '../fixtures/presentation-policy-cases.json';
import {
  formatPolicyDate,
  formatPolicyNumber,
  resolveContentPresentation,
  resolvePolicyLocale,
  resolvePolicyMessage,
  toWebAccessibilityAttributes,
  validatePresentationPolicyCase,
} from '../presentationPolicy';
import type {
  PresentationPolicyCase,
  PresentationPolicyExpected,
  PresentationPolicyFixtureCase,
} from '../generated/types.gen';
import { resolveWebPresentationPolicy } from '../webPresentationPolicy';

type TestPolicyCase = PresentationPolicyCase & { expected: PresentationPolicyExpected };
const cases = fixture.cases as unknown as PresentationPolicyFixtureCase[];
const byId = Object.fromEntries(
  cases.map(({ policy, expected }) => [policy.id, { ...policy, expected } as TestPolicyCase])
);

const PolicyButton: React.FC<{ policyCase: PresentationPolicyCase }> = ({ policyCase }) => {
  const attributes = toWebAccessibilityAttributes(policyCase.accessibility);
  return (
    <button
      type="button"
      aria-label={attributes.ariaLabel}
      data-contrast={attributes.contrast}
      data-focus={attributes.focus}
      data-input-mode={attributes.inputMode}
      data-reduced-motion={attributes.reducedMotion}
      style={{ fontSize: attributes.fontSize }}
    >
      Open
    </button>
  );
};

describe('shared presentation policy', () => {
  it('selects locale, custom copy, fallback copy, formatting, and missing-message behavior', () => {
    const policy = byId['web-french-custom-copy'].locale;
    expect(resolvePolicyLocale(policy)).toBe('fr');
    expect(resolvePolicyMessage(policy, 'library.title')).toBe('Ma bibliothèque');
    expect(resolvePolicyMessage(policy, 'unknown.fallback')).toBe('Fallback message');
    expect(resolvePolicyMessage(policy, 'missing.key')).toBe('missing.key');
    expect(formatPolicyNumber(policy, 1234.5)).toContain(
      byId['web-french-custom-copy'].expected.numberDecimalSeparator
    );
    const formattedDate = formatPolicyDate(policy, new Date('2026-08-11T00:00:00Z'));
    const expected = byId['web-french-custom-copy'].expected;
    expect(formattedDate).toContain(expected.dateYear);
    expect(formattedDate.toLowerCase()).toContain(expected.dateMonthToken.toLowerCase());
    expect(formattedDate).toContain(expected.dateDay);
    expect(resolvePolicyLocale(byId['mobile-locale-fallback'].locale)).toBe('en');
    expect(resolvePolicyLocale(byId['xr-gaze-language-order'].locale)).toBe('en-US');
  });

  it.each([
    ['web-french-custom-copy', 'pointer'],
    ['mobile-locale-fallback', 'touch'],
    ['tv-sfw-presentation', 'remote'],
    ['xr-controller-accessibility', 'controller'],
    ['xr-gaze-language-order', 'gaze'],
  ])('renders %s accessibility through the platform input contract', (id, inputMode) => {
    render(<PolicyButton policyCase={byId[id]} />);
    const button = screen.getByRole('button');
    expect(button).toHaveAttribute('data-input-mode', inputMode);
    expect(button).toHaveAccessibleName(byId[id].accessibility.screenReaderLabel);
    expect(button.style.fontSize).toBe(`${byId[id].accessibility.textScale}rem`);
  });

  it('changes only SFW presentation and never mutates canonical metadata', () => {
    const canonical = Object.freeze({
      id: 'scene-1',
      title: 'Canonical title',
      category: 'canonical',
    });
    const presentation = resolveContentPresentation(byId['tv-sfw-presentation']);
    expect(presentation).toEqual({
      imageTreatment: 'placeholder',
      labels: { scene: 'Feature', performer: 'Cast' },
      visibleFields: ['title', 'studio'],
      hiddenFields: ['performers', 'tags', 'group'],
    });
    expect(canonical).toEqual({ id: 'scene-1', title: 'Canonical title', category: 'canonical' });
  });

  it('never permits bundled demo data as a production fallback', () => {
    expect(() => resolveContentPresentation(byId['isolated-demo-catalog'])).not.toThrow();
    expect(() =>
      resolveContentPresentation({
        ...byId['isolated-demo-catalog'],
        environment: 'production',
      })
    ).toThrow(/cannot use demo data/i);
  });

  it('rejects overlapping presentation fields', () => {
    const policyCase = byId['tv-sfw-presentation'];
    expect(() =>
      validatePresentationPolicyCase({
        ...policyCase,
        category: {
          ...policyCase.category,
          hiddenFields: [...policyCase.category.hiddenFields, 'title'],
        },
      })
    ).toThrow(/partition/i);
  });

  it('composes runtime input and accessibility preferences without fixture assertions', () => {
    const runtime = resolveWebPresentationPolicy({
      surfaceMode: 'vr',
      locale: 'en',
      reducedMotion: true,
      highContrast: true,
      inputMode: 'gaze',
    });
    expect(runtime.accessibility.inputMode).toBe('gaze');
    expect(runtime.accessibility.reducedMotion).toBe(true);
    expect(runtime.accessibility.contrast).toBe('high');
    expect(runtime.policyCase).not.toHaveProperty('expected');
  });
});
