// src/hooks/useAutoplayPreview.ts
import { useState, useEffect, useRef } from 'react';

/**
 * Returns whether a preview video should be playing based on focus dwell time.
 * Spec: focus on card for 2s triggers autoplay preview.
 */
export function useAutoplayPreview(isFocused: boolean, dwellMs = 2000): boolean {
  const [shouldPlay, setShouldPlay] = useState(false);
  const timerRef = useRef<ReturnType<typeof setTimeout> | null>(null);

  useEffect(() => {
    if (isFocused) {
      timerRef.current = setTimeout(() => setShouldPlay(true), dwellMs);
    } else {
      if (timerRef.current) clearTimeout(timerRef.current);
      setShouldPlay(false);
    }
    return () => {
      if (timerRef.current) clearTimeout(timerRef.current);
    };
  }, [isFocused, dwellMs]);

  return shouldPlay;
}
