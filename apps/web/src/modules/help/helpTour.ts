import { t } from '@lingui/core/macro';

type HelpTourSide = 'top' | 'right' | 'bottom' | 'left';
type HelpTourAlign = 'start' | 'center' | 'end';

export interface HelpTourStep {
  id: string;
  element: string | string[];
  title: string;
  description: string;
  side?: HelpTourSide;
  align?: HelpTourAlign;
}

export interface ResolvedHelpTourStep {
  element: Element;
  popover: {
    title: string;
    description: string;
    side?: HelpTourSide;
    align?: HelpTourAlign;
  };
}

interface HelpTourDriverConfig {
  allowClose: boolean;
  animate: boolean;
  doneBtnText: string;
  nextBtnText: string;
  onDestroyed: () => void;
  overlayOpacity: number;
  popoverClass: string;
  prevBtnText: string;
  showProgress: boolean;
  smoothScroll: boolean;
  stagePadding: number;
  stageRadius: number;
  steps: ResolvedHelpTourStep[];
}

interface DriverModule {
  driver: (config: HelpTourDriverConfig) => {
    drive: () => void;
    setConfig: (config: HelpTourDriverConfig) => void;
  };
}

export type DriverImporter = () => Promise<DriverModule>;

export interface StartHelpTourOptions {
  enabled: boolean;
  importDriver?: DriverImporter;
  steps?: HelpTourStep[];
}

export const getDefaultHelpTourSteps = (): HelpTourStep[] => [
  {
    id: 'home',
    element: '[data-help-tour="home"]',
    title: t`Home`,
    description: t`Start here to get back to your main recommendations and library entry points.`,
    side: 'bottom',
    align: 'start',
  },
  {
    id: 'primary-nav',
    element: ['[data-help-tour="primary-nav"]', '[data-help-tour="mobile-primary-nav"]'],
    title: t`Navigation`,
    description: t`Move between scenes, performers, studios, tags, and saved items.`,
    align: 'start',
  },
  {
    id: 'search',
    element: '[data-help-tour="search"]',
    title: t`Search`,
    description: t`Find scenes, performers, studios, or tags from anywhere in the standard app.`,
    side: 'bottom',
    align: 'end',
  },
  {
    id: 'content-category',
    element: '[data-help-tour="content-category"]',
    title: t`Content type`,
    description: t`Choose what kind of content appears while you browse.`,
    side: 'bottom',
    align: 'end',
  },
  {
    id: 'video-type',
    element: '[data-help-tour="video-type"]',
    title: t`Video type`,
    description: t`Show all videos, only VR videos, or hide VR videos while browsing.`,
    side: 'bottom',
    align: 'end',
  },
  {
    id: 'quick-settings',
    element: '[data-help-tour="quick-settings"]',
    title: t`Quick settings`,
    description: t`Adjust common display and personalization controls without leaving the page.`,
    side: 'bottom',
    align: 'end',
  },
  {
    id: 'help',
    element: '[data-help-tour="help"]',
    title: t`Guided Help`,
    description: t`Open Help any time to replay this tour.`,
    side: 'bottom',
    align: 'end',
  },
];

const isUsableElement = (element: Element): boolean => {
  if (typeof window === 'undefined' || !(element instanceof HTMLElement)) {
    return true;
  }

  if (element.hidden || element.getAttribute('aria-hidden') === 'true') {
    return false;
  }

  const style = window.getComputedStyle(element);
  return style.display !== 'none' && style.visibility !== 'hidden';
};

const resolveElement = (
  selectors: string | string[],
  root: ParentNode = document
): Element | null => {
  const selectorList = Array.isArray(selectors) ? selectors : [selectors];

  for (const selector of selectorList) {
    const elements = Array.from(root.querySelectorAll(selector));
    const element = elements.find(isUsableElement);

    if (element) {
      return element;
    }
  }

  return null;
};

export const resolveHelpTourSteps = (
  steps: HelpTourStep[] = getDefaultHelpTourSteps(),
  root?: ParentNode
): ResolvedHelpTourStep[] =>
  steps.flatMap((step) => {
    const element = resolveElement(step.element, root);

    if (!element) {
      return [];
    }

    // The tour package aligns horizontal popovers using physical left and right.
    let { side, align } = step;
    if (window.getComputedStyle(element).direction === 'rtl') {
      if (side === 'left' || side === 'right') side = side === 'left' ? 'right' : 'left';
      else if (align === 'start' || align === 'end') align = align === 'start' ? 'end' : 'start';
    }

    return [
      {
        element,
        popover: {
          title: step.title,
          description: step.description,
          side,
          align,
        },
      },
    ];
  });

const loadDriver: DriverImporter = async () => {
  const [driverModule] = await Promise.all([
    import('driver.js'),
    import('driver.js/dist/driver.css'),
    import('./helpTour.css'),
  ]);

  return { driver: driverModule.driver };
};

export const startHelpTour = async ({
  enabled,
  importDriver = loadDriver,
  steps = getDefaultHelpTourSteps(),
}: StartHelpTourOptions): Promise<boolean> => {
  if (!enabled) {
    return false;
  }

  const resolvedSteps = resolveHelpTourSteps(steps);

  if (resolvedSteps.length === 0) {
    return false;
  }

  const { driver } = await importDriver();
  const root = document.documentElement;
  const motionOptions = () => {
    const allowMotion = root.dataset.motion !== 'reduce';
    return { animate: allowMotion, smoothScroll: allowMotion };
  };
  const config = {
    allowClose: true,
    onDestroyed: () => observer.disconnect(),
    doneBtnText: t`Done`,
    nextBtnText: t`Next`,
    overlayOpacity: 0.62,
    popoverClass: 'stash-help-tour-popover',
    prevBtnText: t`Back`,
    showProgress: true,
    stagePadding: 8,
    stageRadius: 6,
    steps: resolvedSteps,
  };
  const tour = driver({ ...config, ...motionOptions() });
  // Keep future steps in sync even if the device preference changes during the tour.
  const observer = new MutationObserver(() => tour.setConfig({ ...config, ...motionOptions() }));
  observer.observe(root, { attributeFilter: ['data-motion'] });
  try {
    tour.drive();
    return true;
  } catch (error) {
    observer.disconnect();
    throw error;
  }
};
