import { useEffect, useRef } from 'react';

const FOCUSABLE_SELECTOR =
  'a[href], button:not([disabled]), input:not([disabled]), select:not([disabled]), textarea:not([disabled]), summary, [tabindex]:not([tabindex="-1"])';

const visibleFocusableElements = (container: HTMLElement): HTMLElement[] =>
  Array.from(container.querySelectorAll<HTMLElement>(FOCUSABLE_SELECTOR)).filter((element) => {
    if (element.tabIndex < 0 || element.closest('[hidden], [inert]')) return false;
    for (let ancestor: HTMLElement | null = element; ancestor; ancestor = ancestor.parentElement) {
      const style = getComputedStyle(ancestor);
      if (
        style.display === 'none' ||
        style.visibility === 'hidden' ||
        style.visibility === 'collapse'
      )
        return false;
      if (ancestor instanceof HTMLDetailsElement && !ancestor.open) {
        const summary = Array.from(ancestor.children).find((child) => child.tagName === 'SUMMARY');
        if (!summary?.contains(element)) return false;
      }
      if (ancestor === container) break;
    }
    return true;
  });

/**
 * Traps keyboard focus within a container while a modal/dialog is open.
 * Returns a ref to attach to the container element.
 *
 * - On open: saves activeElement, focuses first focusable child
 * - Tab / Shift+Tab cycle within the container
 * - Escape calls onClose
 * - On close: restores focus to the previously active element
 */
export function useFocusTrap(isOpen: boolean, onClose?: () => void) {
  const containerRef = useRef<HTMLDivElement>(null);
  const previousActiveElement = useRef<HTMLElement | null>(null);
  const onCloseRef = useRef(onClose);
  useEffect(() => {
    onCloseRef.current = onClose;
  }, [onClose]);

  useEffect(() => {
    if (!isOpen) return;

    // Save the element that was focused before the modal opened
    previousActiveElement.current = document.activeElement as HTMLElement;

    // Focus first focusable element inside the container
    const container = containerRef.current;
    if (!container) return;

    const focusFirst = () => {
      // The user may already be in a field by the time this frame runs; keep their focus.
      if (container.contains(document.activeElement)) return;
      const focusable = visibleFocusableElements(container);
      if (focusable.length > 0) {
        focusable[0].focus();
      }
    };

    // Delay to allow the DOM to render
    const frame = requestAnimationFrame(focusFirst);

    const handleKeyDown = (e: KeyboardEvent) => {
      if (e.defaultPrevented) return;
      if (e.key === 'Escape' && onCloseRef.current) {
        // The input's React handler runs after this native container listener.
        // Let an open combobox consume Escape before dismissing its parent dialog.
        if (
          e.target instanceof Element &&
          e.target.closest('[role="combobox"][aria-expanded="true"]')
        )
          return;
        e.stopPropagation();
        onCloseRef.current();
        return;
      }

      if (e.key !== 'Tab') return;

      const focusable = visibleFocusableElements(container);
      if (focusable.length === 0) return;

      const first = focusable[0];
      const last = focusable[focusable.length - 1];

      if (e.shiftKey) {
        // Shift+Tab: if on first element, wrap to last
        if (document.activeElement === first) {
          e.preventDefault();
          last.focus();
        }
      } else {
        // Tab: if on last element, wrap to first
        if (document.activeElement === last) {
          e.preventDefault();
          first.focus();
        }
      }
    };

    container.addEventListener('keydown', handleKeyDown);

    return () => {
      cancelAnimationFrame(frame);
      container.removeEventListener('keydown', handleKeyDown);
      // Restore focus when closing
      if (
        previousActiveElement.current &&
        typeof previousActiveElement.current.focus === 'function'
      ) {
        previousActiveElement.current.focus();
      }
    };
  }, [isOpen]);

  return { containerRef };
}
