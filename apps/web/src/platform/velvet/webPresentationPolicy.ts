import type { SurfaceMode } from '../../app/context/SurfaceProvider';
import type { PresentationPolicyCase } from './generated/types.gen';
import {
  resolveContentPresentation,
  toWebAccessibilityAttributes,
  validatePresentationPolicyCase,
} from './presentationPolicy';

interface WebPresentationPolicyInput {
  surfaceMode: SurfaceMode;
  locale: string;
  reducedMotion: boolean;
  highContrast: boolean;
  inputMode: PresentationPolicyCase['accessibility']['inputMode'];
}

export const resolveWebPresentationPolicy = ({
  surfaceMode,
  locale,
  reducedMotion,
  highContrast,
  inputMode,
}: WebPresentationPolicyInput) => {
  const isSFW = surfaceMode === 'sfw';
  const supported = locale.toLowerCase() === 'en' ? ['en'] : [locale, 'en'];
  const policyCase: PresentationPolicyCase = {
    id: `web-${surfaceMode}`,
    environment: 'production',
    locale: {
      requested: locale,
      supported,
      defaultLocale: 'en',
      customTranslations: {},
      messages: { en: { 'scene.label': isSFW ? 'Feature' : 'Scene' } },
      missingMessage: 'fallback_locale_then_key',
      timeZone: 'UTC',
    },
    accessibility: {
      textScale: surfaceMode === 'vr' ? 1.25 : 1,
      reducedMotion,
      contrast: highContrast ? 'high' : 'standard',
      focus: surfaceMode === 'vr' ? 'always' : 'auto',
      screenReaderLabel: isSFW ? 'Feature details' : 'Scene details',
      inputMode,
    },
    category: {
      category: isSFW ? 'sfw' : 'all',
      imageTreatment: isSFW ? 'placeholder' : 'original',
      labelOverrides: isSFW ? { scene: 'Feature', performer: 'Cast' } : {},
      visibleFields: isSFW
        ? ['title', 'studio']
        : ['title', 'performers', 'studio', 'tags', 'group'],
      hiddenFields: isSFW ? ['performers', 'tags', 'group'] : [],
      dataSource: 'configured_server',
      allowDemoFallback: false,
    },
  };
  validatePresentationPolicyCase(policyCase);
  return {
    policyCase,
    accessibility: toWebAccessibilityAttributes(policyCase.accessibility),
    content: resolveContentPresentation(policyCase),
  };
};
