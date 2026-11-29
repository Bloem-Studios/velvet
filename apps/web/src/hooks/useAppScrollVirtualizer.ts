import {
  useVirtualizer,
  useWindowVirtualizer,
  type ReactVirtualizer,
} from '@tanstack/react-virtual';

import { useAppScrollSurface } from '../app/context/AppScrollSurfaceContext';

interface AppScrollVirtualizerOptions {
  count: number;
  estimateSize: (index: number) => number;
  overscan?: number;
  scrollMargin?: number;
}

export const useAppScrollVirtualizer = <TItemElement extends Element = Element>(
  options: AppScrollVirtualizerOptions
): ReactVirtualizer<HTMLElement, TItemElement> | ReactVirtualizer<Window, TItemElement> => {
  const scrollSurface = useAppScrollSurface();
  const elementVirtualizer = useVirtualizer<HTMLElement, TItemElement>({
    ...options,
    enabled: scrollSurface !== null,
    getScrollElement: () => scrollSurface,
  });
  const windowVirtualizer = useWindowVirtualizer<TItemElement>({
    ...options,
    enabled: scrollSurface === null,
  });

  return scrollSurface ? elementVirtualizer : windowVirtualizer;
};
