import PolicyImage from './PolicyImage';
import React, { useEffect, useMemo, useRef, useState } from 'react';
import {
  ChevronLeftIcon,
  ChevronRightIcon,
  PhotoIcon,
  XMarkIcon,
} from '@heroicons/react/24/outline';
import { getProxyPath } from '../utils/media';
import { t } from '@lingui/core/macro';
import { useAppScrollVirtualizer } from '../hooks/useAppScrollVirtualizer';

export interface ImageGridImage {
  id: string;
  title?: string | null;
  paths?: {
    thumbnail?: string | null;
    preview?: string | null;
    image?: string | null;
  };
  performers?: Array<{ id: string; name?: string | null }>;
  studio?: { id: string; name?: string | null } | null;
}

interface ImageGridProps {
  images: ImageGridImage[];
  className?: string;
  hasMore?: boolean;
  sentinelRef?: React.Ref<HTMLDivElement>;
  isAutoLoading?: boolean;
}

const TAILWIND_BREAKPOINTS: Record<string, number> = {
  sm: 640,
  md: 768,
  lg: 1024,
  xl: 1280,
  '2xl': 1536,
};
const ESTIMATED_IMAGE_ROW_HEIGHT = 280;

const getActiveGridColumnCount = (className: string, viewportWidth: number): number => {
  const columnClasses = className
    .split(/\s+/)
    .map((token) => token.match(/^(?:(sm|md|lg|xl|2xl):)?grid-cols-(\d+)$/))
    .filter((match): match is RegExpMatchArray => match !== null);

  return columnClasses.reduce((activeColumns, match) => {
    const breakpoint = match[1];
    const columns = Number(match[2]);

    if (!breakpoint || viewportWidth >= TAILWIND_BREAKPOINTS[breakpoint]) {
      return columns;
    }

    return activeColumns;
  }, 1);
};

const getGridGapPx = (className: string): number => {
  const gapMatch = className.match(/(?:^|\s)gap-(\d+)(?:\s|$)/);
  if (!gapMatch) return 0;

  return Number(gapMatch[1]) * 4;
};

const useViewportWidth = (): number => {
  const [viewportWidth, setViewportWidth] = useState(() =>
    typeof window === 'undefined' ? 1024 : window.innerWidth
  );

  useEffect(() => {
    const handleResize = () => setViewportWidth(window.innerWidth);

    window.addEventListener('resize', handleResize);
    return () => window.removeEventListener('resize', handleResize);
  }, []);

  return viewportWidth;
};

const getImageLabel = (image: ImageGridImage, index: number) => image.title || `Image ${index + 1}`;

const getThumbUrl = (image: ImageGridImage) =>
  getProxyPath(image.paths?.thumbnail || image.paths?.preview || image.paths?.image || null);

const getFullUrl = (image: ImageGridImage) =>
  getProxyPath(image.paths?.image || image.paths?.preview || image.paths?.thumbnail || null);

const getMetadataLabel = (image: ImageGridImage): string => {
  const performers = image.performers?.map((performer) => performer.name).filter(Boolean) || [];
  const metadata = [...performers];

  if (image.studio?.name) {
    metadata.push(image.studio.name);
  }

  return metadata.join(' · ');
};

const getPerformerNames = (image: ImageGridImage): string[] =>
  image.performers?.map((performer) => performer.name).filter((name): name is string => !!name) ||
  [];

const ImageGrid: React.FC<ImageGridProps> = ({
  images,
  className = 'grid grid-cols-2 gap-3 sm:grid-cols-3 lg:grid-cols-4 2xl:grid-cols-6',
  hasMore = false,
  sentinelRef,
  isAutoLoading = false,
}) => {
  const visibleImages = useMemo(
    () => images.filter((image) => getThumbUrl(image) && getFullUrl(image)),
    [images]
  );
  const gridRef = useRef<HTMLDivElement>(null);
  const viewportWidth = useViewportWidth();
  const columnCount = getActiveGridColumnCount(className, viewportWidth);
  const rowGap = getGridGapPx(className);
  const [selectedIndex, setSelectedIndex] = useState<number | null>(null);
  const selectedImage = selectedIndex === null ? null : visibleImages[selectedIndex];
  const selectedLabel =
    selectedImage && selectedIndex !== null ? getImageLabel(selectedImage, selectedIndex) : '';
  const selectedPerformerNames = selectedImage ? getPerformerNames(selectedImage) : [];

  const imageRows = useMemo(() => {
    const rows: ImageGridImage[][] = [];

    for (let index = 0; index < visibleImages.length; index += columnCount) {
      rows.push(visibleImages.slice(index, index + columnCount));
    }

    return rows;
  }, [columnCount, visibleImages]);

  const scrollMargin = gridRef.current?.offsetTop ?? 0;
  const rowVirtualizer = useAppScrollVirtualizer<HTMLDivElement>({
    count: imageRows.length,
    estimateSize: () => ESTIMATED_IMAGE_ROW_HEIGHT + rowGap,
    overscan: 3,
    scrollMargin,
  });

  useEffect(() => {
    if (selectedIndex === null) return undefined;

    const handleKeyDown = (event: KeyboardEvent) => {
      if (event.key === 'Escape') {
        setSelectedIndex(null);
      }
    };

    document.addEventListener('keydown', handleKeyDown);
    return () => document.removeEventListener('keydown', handleKeyDown);
  }, [selectedIndex]);

  const moveSelection = (offset: number) => {
    setSelectedIndex((current) => {
      const nextIndex = current === null ? 0 : current + offset;
      return (nextIndex + visibleImages.length) % visibleImages.length;
    });
  };

  if (visibleImages.length === 0) {
    return null;
  }

  return (
    <>
      <div ref={gridRef} data-testid="virtual-images-grid">
        <div className="relative w-full" style={{ height: `${rowVirtualizer.getTotalSize()}px` }}>
          {rowVirtualizer.getVirtualItems().map((virtualRow) => {
            const rowImages = imageRows[virtualRow.index];
            if (!rowImages) return null;

            const isLastRow = virtualRow.index === imageRows.length - 1;

            return (
              <div
                key={virtualRow.key}
                ref={rowVirtualizer.measureElement}
                className="absolute left-0 top-0 w-full"
                data-index={virtualRow.index}
                style={{
                  transform: `translateY(${virtualRow.start - scrollMargin}px)`,
                  paddingBottom: isLastRow ? 0 : `${rowGap}px`,
                }}
              >
                <div className={className}>
                  {rowImages.map((image) => {
                    const index = visibleImages.findIndex((entry) => entry.id === image.id);
                    const label = getImageLabel(image, index);
                    const thumbUrl = getThumbUrl(image);
                    const metadata = getMetadataLabel(image);

                    return (
                      <button
                        key={image.id}
                        type="button"
                        onClick={() => setSelectedIndex(index)}
                        className="group relative aspect-[3/4] overflow-hidden rounded-lg border border-noir-800 bg-noir-900 text-start transition-colors hover:border-noir-600 focus:outline-none focus:ring-2 focus:ring-crimson-500"
                        aria-label={`Open ${label}`}
                      >
                        {thumbUrl ? (
                          <PolicyImage
                            src={thumbUrl}
                            alt={label}
                            className="h-full w-full object-cover transition duration-200 group-hover:scale-[1.02]"
                            loading="lazy"
                          />
                        ) : (
                          <div className="flex h-full w-full items-center justify-center bg-noir-800">
                            <PhotoIcon className="h-10 w-10 text-pearl-500" />
                          </div>
                        )}
                        {(image.title || metadata) && (
                          <span className="absolute inset-x-0 bottom-0 bg-gradient-to-t from-noir-950/90 to-transparent p-3">
                            {image.title && (
                              <span className="block truncate text-sm font-medium text-pearl-50">
                                <bdi>{image.title}</bdi>
                              </span>
                            )}
                            {metadata && (
                              <span className="block truncate text-xs text-pearl-400">
                                {metadata}
                              </span>
                            )}
                          </span>
                        )}
                      </button>
                    );
                  })}
                </div>
              </div>
            );
          })}
        </div>
      </div>

      {hasMore && (
        <div ref={sentinelRef} className="flex justify-center py-8">
          {isAutoLoading && (
            <div className="h-8 w-8 animate-spin rounded-full border-b-2 border-pearl-400"></div>
          )}
        </div>
      )}

      {!hasMore && visibleImages.length > 0 && (
        <div className="py-6 text-center text-sm text-pearl-500">{t`All images loaded`}</div>
      )}

      {selectedImage && selectedIndex !== null && (
        <div
          className="fixed inset-0 z-50 flex items-center justify-center bg-noir-950/95 p-4"
          role="dialog"
          aria-modal="true"
          aria-label={selectedLabel}
        >
          <button
            type="button"
            onClick={() => setSelectedIndex(null)}
            className="absolute end-4 top-4 rounded-full bg-noir-850 p-2 text-pearl-100 transition hover:bg-noir-800"
            aria-label={t`Close image viewer`}
          >
            <XMarkIcon className="h-6 w-6" />
          </button>

          {visibleImages.length > 1 && (
            <button
              type="button"
              onClick={() => moveSelection(-1)}
              className="absolute start-4 top-1/2 -translate-y-1/2 rounded-full bg-noir-850 p-2 text-pearl-100 transition hover:bg-noir-800"
              aria-label={t`Previous image`}
            >
              <ChevronLeftIcon className="rtl:-scale-x-100 h-7 w-7" />
            </button>
          )}

          <PolicyImage
            src={getFullUrl(selectedImage) || '/placeholder.svg'}
            alt={selectedLabel}
            className="max-h-[88vh] max-w-full rounded-lg object-contain"
          />

          {visibleImages.length > 1 && (
            <button
              type="button"
              onClick={() => moveSelection(1)}
              className="absolute end-4 top-1/2 -translate-y-1/2 rounded-full bg-noir-850 p-2 text-pearl-100 transition hover:bg-noir-800"
              aria-label={t`Next image`}
            >
              <ChevronRightIcon className="rtl:-scale-x-100 h-7 w-7" />
            </button>
          )}

          <div className="absolute bottom-4 left-1/2 flex max-w-[calc(100vw-2rem)] -translate-x-1/2 flex-col items-center gap-2">
            {selectedPerformerNames.length > 0 && (
              <div className="flex max-w-full flex-wrap justify-center gap-2 rounded bg-noir-850/95 px-3 py-2 text-sm text-pearl-100">
                {selectedPerformerNames.map((performerName) => (
                  <span
                    key={performerName}
                    className="max-w-[14rem] truncate rounded bg-noir-700 px-2 py-1"
                  >
                    <bdi>{performerName}</bdi>
                  </span>
                ))}
              </div>
            )}
            <div className="rounded bg-noir-850 px-3 py-1 text-sm text-pearl-200">
              {selectedIndex + 1} / {visibleImages.length}
            </div>
          </div>
        </div>
      )}
    </>
  );
};

export default ImageGrid;
