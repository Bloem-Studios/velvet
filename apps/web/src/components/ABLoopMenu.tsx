import React from 'react';
import { DefaultMenuItem } from '@vidstack/react/player/layouts/default';

import { t } from '@lingui/core/macro';

interface ABLoopMenuProps {
  loopStart: number | null;
  loopEnd: number | null;
  onSetLoopStart: () => void;
  onSetLoopEnd: () => void;
  onClearLoop: () => void;
  /** Saves the range as a clip; offered only while a range is set. */
  onSaveClip?: () => void;
}

function formatLoopTime(value: number | null) {
  if (value == null || Number.isNaN(value)) {
    return '—';
  }

  const totalSeconds = Math.max(0, Math.floor(value));
  const minutes = Math.floor(totalSeconds / 60);
  const seconds = totalSeconds % 60;
  return `${minutes}:${String(seconds).padStart(2, '0')}`;
}

const ABLoopMenu: React.FC<ABLoopMenuProps> = ({
  loopStart,
  loopEnd,
  onSetLoopStart,
  onSetLoopEnd,
  onClearLoop,
  onSaveClip,
}) => {
  const hasLoop = loopStart != null && loopEnd != null && loopEnd > loopStart;

  return (
    <DefaultMenuItem label="A-B Loop">
      <div className="flex flex-col gap-2 p-2 text-sm text-pearl-100">
        <div className="text-xs text-pearl-400">
          {t`A:`} {formatLoopTime(loopStart)} {t`· B:`} {formatLoopTime(loopEnd)}
        </div>
        <div className="flex gap-2">
          <button
            type="button"
            onClick={onSetLoopStart}
            className="vds-button"
            aria-label={t`Set loop start`}
          >
            {t`Set A`}
          </button>
          <button
            type="button"
            onClick={onSetLoopEnd}
            className="vds-button"
            aria-label={t`Set loop end`}
            disabled={loopStart == null}
          >
            {t`Set B`}
          </button>
          <button
            type="button"
            onClick={onClearLoop}
            className="vds-button"
            aria-label={t`Clear loop`}
            disabled={!hasLoop && loopStart == null && loopEnd == null}
          >
            {t`Clear`}
          </button>
        </div>
        {onSaveClip && hasLoop ? (
          <button
            type="button"
            onClick={onSaveClip}
            className="vds-button w-full"
            aria-label={t`Save this range as a clip`}
          >
            {t`Save clip`}
          </button>
        ) : null}
      </div>
    </DefaultMenuItem>
  );
};

export default ABLoopMenu;
