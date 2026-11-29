import React, { useCallback, useEffect, useRef, useState } from 'react';
import { t } from '@lingui/core/macro';

const LETTERS = ['#', ...Array.from('ABCDEFGHIJKLMNOPQRSTUVWXYZ')];

interface AlphabetScrollBarProps {
  currentLetter: string;
  availableLetters: Set<string>;
  onLetterChange: (letter: string) => void;
  loadingLetter?: string | null;
  /** @deprecated No longer used — desktop rail is always fixed-positioned */
  desktopClassName?: string;
  /** Ref to the scrollable container to watch for scroll position tracking */
  scrollContainerRef?: React.RefObject<HTMLElement>;
  /** Data attribute on letter group elements (default: 'data-letter') */
  letterGroupAttribute?: string;
  /** Called when the visible letter changes due to scrolling */
  onScrollLetterChange?: (letter: string) => void;
}

const AlphabetScrollBar: React.FC<AlphabetScrollBarProps> = ({
  currentLetter,
  availableLetters,
  onLetterChange,
  loadingLetter,
  scrollContainerRef,
  letterGroupAttribute = 'data-letter',
  onScrollLetterChange,
}) => {
  const railRef = useRef<HTMLDivElement>(null);
  const isDraggingRef = useRef(false);
  const lastNavigatedRef = useRef<string | null>(null);

  const [isDragging, setIsDragging] = useState(false);
  const [activeLetter, setActiveLetter] = useState<string | null>(null);
  const [bubbleY, setBubbleY] = useState(0);

  const getLetterFromY = useCallback((clientY: number): string | null => {
    const rail = railRef.current;
    if (!rail) return null;

    const rect = rail.getBoundingClientRect();
    const relativeY = clientY - rect.top;
    const index = Math.floor((relativeY / rect.height) * LETTERS.length);
    const clampedIndex = Math.max(0, Math.min(LETTERS.length - 1, index));

    return LETTERS[clampedIndex];
  }, []);

  const navigateToLetter = useCallback(
    (letter: string, clientY?: number) => {
      setActiveLetter(letter);
      if (typeof clientY === 'number') {
        setBubbleY(clientY);
      }

      if (lastNavigatedRef.current !== letter) {
        lastNavigatedRef.current = letter;
        onLetterChange(letter);
      }
    },
    [onLetterChange]
  );

  const handlePointerInteraction = useCallback(
    (clientY: number) => {
      const letter = getLetterFromY(clientY);
      if (!letter) return;
      navigateToLetter(letter, clientY);
    },
    [getLetterFromY, navigateToLetter]
  );

  const endDrag = useCallback(() => {
    isDraggingRef.current = false;
    setIsDragging(false);
    setActiveLetter(null);
    lastNavigatedRef.current = null;
  }, []);

  useEffect(() => {
    const handleMouseMove = (event: MouseEvent) => {
      if (!isDraggingRef.current) return;
      handlePointerInteraction(event.clientY);
    };

    const handleMouseUp = () => {
      if (isDraggingRef.current) {
        endDrag();
      }
    };

    window.addEventListener('mousemove', handleMouseMove);
    window.addEventListener('mouseup', handleMouseUp);

    return () => {
      window.removeEventListener('mousemove', handleMouseMove);
      window.removeEventListener('mouseup', handleMouseUp);
    };
  }, [endDrag, handlePointerInteraction]);

  const handleMouseDown = useCallback(
    (event: React.MouseEvent) => {
      event.preventDefault();
      isDraggingRef.current = true;
      setIsDragging(true);
      handlePointerInteraction(event.clientY);
    },
    [handlePointerInteraction]
  );

  const handleTouchStart = useCallback(
    (event: React.TouchEvent) => {
      isDraggingRef.current = true;
      setIsDragging(true);
      handlePointerInteraction(event.touches[0].clientY);
    },
    [handlePointerInteraction]
  );

  const handleTouchMove = useCallback(
    (event: React.TouchEvent) => {
      if (!isDraggingRef.current) return;
      handlePointerInteraction(event.touches[0].clientY);
    },
    [handlePointerInteraction]
  );

  const handleTouchEnd = useCallback(() => {
    endDrag();
  }, [endDrag]);

  // Scroll position tracking
  useEffect(() => {
    if (!scrollContainerRef || !onScrollLetterChange) return;

    const container = scrollContainerRef.current;
    if (!container) return;

    const handleScroll = () => {
      const selector = `[${letterGroupAttribute}]`;
      const groups = Array.from(document.querySelectorAll<HTMLElement>(selector));
      if (groups.length === 0) return;

      // Find the last group whose top is at or above the middle of the viewport
      const viewportMid = window.innerHeight / 2;
      let currentGroup: HTMLElement | null = null;

      for (const group of groups) {
        const rect = group.getBoundingClientRect();
        if (rect.top <= viewportMid) {
          currentGroup = group;
        } else {
          break;
        }
      }

      if (!currentGroup) {
        currentGroup = groups[0] ?? null;
      }

      if (currentGroup) {
        const letter = currentGroup.getAttribute(letterGroupAttribute) || '';
        if (letter) {
          onScrollLetterChange(letter);
        }
      }
    };

    container.addEventListener('scroll', handleScroll, { passive: true });
    return () => container.removeEventListener('scroll', handleScroll);
  }, [scrollContainerRef, letterGroupAttribute, onScrollLetterChange]);

  const indicatorLetter = activeLetter || currentLetter;
  const railRect = railRef.current?.getBoundingClientRect();
  const rtl = railRect && document.documentElement.dir === 'rtl';
  const indicatorEnd = railRect ? (rtl ? railRect.right : window.innerWidth - railRect.left) + 12 : 74;

  return (
    <>
      {/* Mobile letter grid */}
      <div className="border-b border-noir-800/50 bg-noir-950/95 px-1 py-1.5 backdrop-blur-md md:hidden">
        <div className="flex flex-wrap justify-center gap-[3px]">
          {LETTERS.map((letter) => {
            const isCurrent = currentLetter === letter;
            return (
              <button
                key={letter}
                type="button"
                onClick={() => onLetterChange(letter)}
                className={`flex items-center justify-center rounded font-mono text-[11px] leading-none transition-all duration-150 h-7 w-7
                  ${
                    isCurrent
                      ? 'bg-crimson-600/85 text-pearl-50'
                      : 'text-pearl-400 active:bg-noir-700'
                  }`}
              >
                {letter === '#' ? '#' : letter}
              </button>
            );
          })}
        </div>
      </div>

      {/* Desktop drag bubble indicator */}
      {isDragging && indicatorLetter && (
        <div
          className="pointer-events-none fixed z-50"
          style={{ insetInlineEnd: indicatorEnd, top: bubbleY - 24, transition: 'top 80ms ease-out' }}
        >
          <div className="rounded-lg border border-noir-700/90 bg-noir-950/95 px-4 py-3 shadow-dropdown backdrop-blur-md">
            <div className="text-xs font-medium uppercase tracking-wide text-pearl-500">
              {t`Jump`}
            </div>
            <div
              className={`mt-1 font-semibold text-xl ${
                availableLetters.has(indicatorLetter) ? 'text-pearl-50' : 'text-pearl-600'
              }`}
            >
              {indicatorLetter === '#' ? '0-9' : indicatorLetter}
            </div>
          </div>
        </div>
      )}

      {/* Desktop vertical rail — fixed to the inline end of viewport, centered vertically */}
      <div
        ref={railRef}
        className="hidden md:flex fixed end-4 top-1/2 -translate-y-1/2 z-40 select-none"
        style={{ touchAction: 'none' }}
        onMouseDown={handleMouseDown}
        onTouchStart={handleTouchStart}
        onTouchMove={handleTouchMove}
        onTouchEnd={handleTouchEnd}
      >
        <div className="rounded-2xl border border-noir-800/80 bg-noir-950/78 px-2 py-3 shadow-[0_10px_30px_rgba(0,0,0,0.25)] backdrop-blur-sm">
          <div className="flex flex-col gap-1">
            {LETTERS.map((letter) => {
              const isAvailable = availableLetters.has(letter);
              const isCurrent = currentLetter === letter;
              const isActive = activeLetter === letter;
              const isLoading = loadingLetter === letter;

              const stateClasses =
                isActive || isCurrent
                  ? 'bg-crimson-600/85 text-pearl-50'
                  : isAvailable
                    ? 'text-pearl-300 hover:bg-noir-800 hover:text-pearl-50'
                    : 'text-pearl-600 hover:bg-noir-900';

              return (
                <button
                  key={letter}
                  type="button"
                  aria-label={letter === '#' ? 'Jump to 0-9' : `Jump to ${letter}`}
                  onClick={() => navigateToLetter(letter)}
                  className={`relative flex items-center justify-center rounded-md font-mono leading-none transition-all duration-150
                    h-6 w-7 text-sm
                    lg:h-6 lg:w-7 lg:text-sm
                    ${stateClasses}`}
                >
                  {isLoading ? (
                    <span className="h-2.5 w-2.5 animate-spin rounded-full border border-transparent border-t-crimson-300" />
                  ) : (
                    letter
                  )}
                </button>
              );
            })}
          </div>
        </div>
      </div>
    </>
  );
};

export default AlphabetScrollBar;
