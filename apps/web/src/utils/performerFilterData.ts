import { t } from '@lingui/core/macro';

/** Static filter option lists for performer attributes */

export interface FilterOption {
  value: string;
  label: string;
}

// Every gender is offered under every content setting (rule v2): a performer follows
// their scenes, so a trans scene can list a cis performer and a straight one a trans performer.
export const getGenderOptions = (): FilterOption[] => [
  { value: 'male', label: t`Male` },
  { value: 'female', label: t`Female` },
  { value: 'transgender_male', label: t`Trans Male` },
  { value: 'transgender_female', label: t`Trans Female` },
  { value: 'intersex', label: t`Intersex` },
  { value: 'non_binary', label: t`Non-Binary` },
];

export const getGenderLabel = (value: string | null | undefined): string => {
  if (!value) return '';

  const normalizedValue = value.trim().toLowerCase().replace(/\s+/g, '_');
  const option = getGenderOptions().find((genderOption) => genderOption.value === normalizedValue);

  return option?.label ?? value.replace(/_/g, ' ');
};

export const getEyeColorOptions = (): FilterOption[] => [
  { value: 'Blue', label: t`Blue` },
  { value: 'Brown', label: t`Brown` },
  { value: 'Green', label: t`Green` },
  { value: 'Hazel', label: t`Hazel` },
  { value: 'Grey', label: t`Grey` },
  { value: 'Amber', label: t`Amber` },
  { value: 'Black', label: t`Black` },
];

export const getHairColorOptions = (): FilterOption[] => [
  { value: 'Black', label: t`Black` },
  { value: 'Blonde', label: t`Blonde` },
  { value: 'Brown', label: t`Brown` },
  { value: 'Red', label: t`Red` },
  { value: 'Auburn', label: t`Auburn` },
  { value: 'Grey', label: t`Grey` },
  { value: 'White', label: t`White` },
  { value: 'Bald', label: t`Bald` },
];

export const GENDER_OPTIONS: FilterOption[] = getGenderOptions();
export const EYE_COLOR_OPTIONS: FilterOption[] = getEyeColorOptions();
export const HAIR_COLOR_OPTIONS: FilterOption[] = getHairColorOptions();
