import React, { useEffect, useRef, useState } from 'react';
import { t } from '@lingui/core/macro';

import type { PersonalizationToggle } from '../hooks/usePersonalizationToggle';

type Variant = 'compact' | 'page';

const STYLES: Record<Variant, { input: string; button: string; error: string }> = {
  compact: {
    input:
      'flex-1 h-10 px-3 text-xs bg-noir-900 border border-noir-600 rounded-lg text-pearl-200 placeholder:text-pearl-500 focus:outline-none focus:border-pearl-500 transition-colors',
    button:
      'h-10 px-3 text-xs bg-noir-700 hover:bg-noir-600 text-pearl-300 rounded-lg transition-colors disabled:opacity-40',
    error: 'text-xs text-pearl-500',
  },
  page: {
    input:
      'flex-1 h-10 px-3 text-sm bg-noir-900 border border-noir-600 rounded-lg text-pearl-200 placeholder:text-pearl-500 focus:outline-none focus:border-pearl-500 transition-colors',
    button:
      'h-10 px-4 text-sm bg-noir-700 hover:bg-noir-600 text-pearl-300 rounded-lg transition-colors disabled:opacity-40',
    error: 'text-xs text-pearl-500',
  },
};

interface PersonalizationPinPromptProps {
  gate: PersonalizationToggle;
  idPrefix: string;
  variant?: Variant;
}

// The PIN form (while Core requires a PIN) and the last error, for any personalization switch.
const PersonalizationPinPrompt: React.FC<PersonalizationPinPromptProps> = ({
  gate,
  idPrefix,
  variant = 'compact',
}) => {
  const [pin, setPin] = useState('');
  const inputRef = useRef<HTMLInputElement>(null);
  const styles = STYLES[variant];
  const errorId = `${idPrefix}-pin-error`;

  useEffect(() => {
    if (!gate.isPromptOpen) {
      setPin('');
      return;
    }
    const timerId = setTimeout(() => inputRef.current?.focus(), 50);
    return () => clearTimeout(timerId);
  }, [gate.isPromptOpen]);

  const handleSubmit = async (event: React.FormEvent) => {
    event.preventDefault();
    if (!pin.trim() || gate.isBusy) return;
    const entered = pin;
    setPin('');
    await gate.submitPin(entered);
  };

  return (
    <>
      {gate.isPromptOpen && (
        <form onSubmit={handleSubmit} className="space-y-2">
          <div className="flex items-center gap-2">
            <input
              ref={inputRef}
              type="password"
              value={pin}
              onChange={(event) => setPin(event.target.value)}
              placeholder={t`Enter PIN`}
              aria-label={t`Personalization PIN`}
              aria-describedby={gate.error ? errorId : undefined}
              maxLength={64}
              className={styles.input}
              autoComplete="off"
            />
            <button type="submit" disabled={gate.isBusy || !pin.trim()} className={styles.button}>
              {gate.isBusy ? '...' : t`OK`}
            </button>
          </div>
        </form>
      )}
      {gate.error && (
        <p id={errorId} role="alert" className={styles.error}>
          {gate.error}
        </p>
      )}
    </>
  );
};

export default PersonalizationPinPrompt;
