import type {
  AccessibilityPresentationPolicy,
  CategoryPresentationPolicy,
  LocalePresentationPolicy,
  PresentationPolicyCase,
} from './generated/types.gen.js';

export const resolvePolicyLocale = (policy: LocalePresentationPolicy): string => {
  const requested = policy.requested.toLowerCase();
  const exact = policy.supported.find((locale) => locale.toLowerCase() === requested);
  if (exact) return exact;
  const language = requested.split('-')[0];
  return (
    policy.supported.find((locale) => locale.toLowerCase().split('-')[0] === language) ??
    policy.defaultLocale
  );
};

export const resolvePolicyMessage = (policy: LocalePresentationPolicy, key: string): string => {
  if (Object.prototype.hasOwnProperty.call(policy.customTranslations, key)) {
    return policy.customTranslations[key];
  }
  const locale = resolvePolicyLocale(policy);
  return policy.messages[locale]?.[key] ?? policy.messages[policy.defaultLocale]?.[key] ?? key;
};

export const formatPolicyNumber = (policy: LocalePresentationPolicy, value: number): string =>
  new Intl.NumberFormat(resolvePolicyLocale(policy)).format(value);

export const formatPolicyDate = (policy: LocalePresentationPolicy, value: Date): string =>
  new Intl.DateTimeFormat(resolvePolicyLocale(policy), {
    dateStyle: 'medium',
    timeZone: policy.timeZone,
  }).format(value);

const PRESENTATION_FIELDS = new Set(['title', 'performers', 'studio', 'tags', 'group']);

export const validatePresentationPolicyCase = (policyCase: PresentationPolicyCase): void => {
  if (
    !policyCase.locale.supported.some(
      (locale) => locale.toLowerCase() === policyCase.locale.defaultLocale.toLowerCase()
    )
  ) {
    throw new Error('The default locale must be included in supported locales.');
  }
  const visible = new Set(policyCase.category.visibleFields);
  const governed = new Set<string>([...visible, ...policyCase.category.hiddenFields]);
  if (
    policyCase.category.hiddenFields.some((field) => visible.has(field)) ||
    [...governed].some((field) => !PRESENTATION_FIELDS.has(field)) ||
    [...PRESENTATION_FIELDS].some((field) => !governed.has(field))
  ) {
    throw new Error(
      'Presentation fields must form one complete, non-overlapping visible or hidden partition.'
    );
  }
  if (
    policyCase.environment === 'production' &&
    (policyCase.category.dataSource === 'bundled_demo' || policyCase.category.allowDemoFallback)
  ) {
    throw new Error('Production presentation policy cannot use demo data.');
  }
};

export interface ContentPresentation {
  imageTreatment: CategoryPresentationPolicy['imageTreatment'];
  labels: Record<string, string>;
  visibleFields: string[];
  hiddenFields: string[];
}

export const resolveContentPresentation = (
  policyCase: PresentationPolicyCase
): ContentPresentation => {
  validatePresentationPolicyCase(policyCase);
  return {
    imageTreatment: policyCase.category.imageTreatment,
    labels: { ...policyCase.category.labelOverrides },
    visibleFields: [...policyCase.category.visibleFields],
    hiddenFields: [...policyCase.category.hiddenFields],
  };
};

export interface WebAccessibilityAttributes {
  fontSize: string;
  reducedMotion: boolean;
  contrast: AccessibilityPresentationPolicy['contrast'];
  focus: AccessibilityPresentationPolicy['focus'];
  ariaLabel: string;
  inputMode: AccessibilityPresentationPolicy['inputMode'];
}

export const toWebAccessibilityAttributes = (
  policy: AccessibilityPresentationPolicy
): WebAccessibilityAttributes => ({
  fontSize: `${policy.textScale}rem`,
  reducedMotion: policy.reducedMotion,
  contrast: policy.contrast,
  focus: policy.focus,
  ariaLabel: policy.screenReaderLabel,
  inputMode: policy.inputMode,
});
