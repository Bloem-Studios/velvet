// @vitest-environment node
import { describe, it, expect } from 'vitest';

import {
  GENDER_OPTIONS,
  EYE_COLOR_OPTIONS,
  HAIR_COLOR_OPTIONS,
  getGenderLabel,
  getGenderOptions,
  type FilterOption,
} from '../performerFilterData';

// -------------------------------------------------------------------
// Shared shape validator
// -------------------------------------------------------------------
function expectValidFilterOption(option: FilterOption) {
  expect(typeof option.value).toBe('string');
  expect(option.value.length).toBeGreaterThan(0);
  expect(typeof option.label).toBe('string');
  expect(option.label.length).toBeGreaterThan(0);
}

// -------------------------------------------------------------------
// GENDER_OPTIONS
// -------------------------------------------------------------------
describe('GENDER_OPTIONS', () => {
  it('has 6 entries', () => {
    expect(GENDER_OPTIONS).toHaveLength(6);
  });

  it('every option has non-empty value and label strings', () => {
    GENDER_OPTIONS.forEach(expectValidFilterOption);
  });

  it('contains male option', () => {
    expect(GENDER_OPTIONS.some((o) => o.value === 'male')).toBe(true);
  });

  it('contains female option', () => {
    expect(GENDER_OPTIONS.some((o) => o.value === 'female')).toBe(true);
  });

  it('contains transgender_male option', () => {
    expect(GENDER_OPTIONS.some((o) => o.value === 'transgender_male')).toBe(true);
  });

  it('contains transgender_female option', () => {
    expect(GENDER_OPTIONS.some((o) => o.value === 'transgender_female')).toBe(true);
  });

  it('contains intersex option', () => {
    expect(GENDER_OPTIONS.some((o) => o.value === 'intersex')).toBe(true);
  });

  it('contains non_binary option', () => {
    expect(GENDER_OPTIONS.some((o) => o.value === 'non_binary')).toBe(true);
  });

  it('all value strings are unique', () => {
    const values = GENDER_OPTIONS.map((o) => o.value);
    expect(new Set(values).size).toBe(values.length);
  });

  it('all label strings are unique', () => {
    const labels = GENDER_OPTIONS.map((o) => o.label);
    expect(new Set(labels).size).toBe(labels.length);
  });

  it('formats GraphQL gender enum values with localized display labels', () => {
    for (const value of ['male', 'female', 'transgender_female']) {
      expect(getGenderLabel(value.toUpperCase())).toBe(
        GENDER_OPTIONS.find((option) => option.value === value)?.label
      );
    }
  });

  // Rule v2: a performer follows their scenes, so every gender is offered under every
  // content setting; the options take no content setting.
  it('offers every gender whatever the content setting', () => {
    expect(getGenderOptions.length).toBe(0);
    expect(getGenderOptions().map((option) => option.value)).toEqual(
      GENDER_OPTIONS.map((option) => option.value)
    );
  });
});

// -------------------------------------------------------------------
// EYE_COLOR_OPTIONS
// -------------------------------------------------------------------
describe('EYE_COLOR_OPTIONS', () => {
  it('has 7 entries', () => {
    expect(EYE_COLOR_OPTIONS).toHaveLength(7);
  });

  it('every option has non-empty value and label strings', () => {
    EYE_COLOR_OPTIONS.forEach(expectValidFilterOption);
  });

  it('contains Blue option', () => {
    const opt = EYE_COLOR_OPTIONS.find((o) => o.value === 'Blue');
    expect(opt).toBeDefined();
  });

  it('contains Brown option', () => {
    expect(EYE_COLOR_OPTIONS.some((o) => o.value === 'Brown')).toBe(true);
  });

  it('contains Green option', () => {
    expect(EYE_COLOR_OPTIONS.some((o) => o.value === 'Green')).toBe(true);
  });

  it('contains Hazel option', () => {
    expect(EYE_COLOR_OPTIONS.some((o) => o.value === 'Hazel')).toBe(true);
  });

  it('contains Gray option', () => {
    expect(EYE_COLOR_OPTIONS.some((o) => o.value === 'Grey')).toBe(true);
  });

  it('contains Amber option', () => {
    expect(EYE_COLOR_OPTIONS.some((o) => o.value === 'Amber')).toBe(true);
  });

  it('contains Black option', () => {
    expect(EYE_COLOR_OPTIONS.some((o) => o.value === 'Black')).toBe(true);
  });

  it('all values are unique', () => {
    const values = EYE_COLOR_OPTIONS.map((o) => o.value);
    expect(new Set(values).size).toBe(values.length);
  });
});

// -------------------------------------------------------------------
// HAIR_COLOR_OPTIONS
// -------------------------------------------------------------------
describe('HAIR_COLOR_OPTIONS', () => {
  it('has 8 entries', () => {
    expect(HAIR_COLOR_OPTIONS).toHaveLength(8);
  });

  it('every option has non-empty value and label strings', () => {
    HAIR_COLOR_OPTIONS.forEach(expectValidFilterOption);
  });

  it('contains Black option', () => {
    expect(HAIR_COLOR_OPTIONS.some((o) => o.value === 'Black')).toBe(true);
  });

  it('contains Blonde option', () => {
    expect(HAIR_COLOR_OPTIONS.some((o) => o.value === 'Blonde')).toBe(true);
  });

  it('contains Brown option', () => {
    expect(HAIR_COLOR_OPTIONS.some((o) => o.value === 'Brown')).toBe(true);
  });

  it('contains Red option', () => {
    expect(HAIR_COLOR_OPTIONS.some((o) => o.value === 'Red')).toBe(true);
  });

  it('contains Auburn option', () => {
    expect(HAIR_COLOR_OPTIONS.some((o) => o.value === 'Auburn')).toBe(true);
  });

  it('contains Gray option', () => {
    expect(HAIR_COLOR_OPTIONS.some((o) => o.value === 'Grey')).toBe(true);
  });

  it('contains White option', () => {
    expect(HAIR_COLOR_OPTIONS.some((o) => o.value === 'White')).toBe(true);
  });

  it('contains Bald option', () => {
    expect(HAIR_COLOR_OPTIONS.some((o) => o.value === 'Bald')).toBe(true);
  });

  it('all values are unique', () => {
    const values = HAIR_COLOR_OPTIONS.map((o) => o.value);
    expect(new Set(values).size).toBe(values.length);
  });
});
