import React from 'react';
import { t } from '@lingui/core/macro';
import {
  openProblemReport,
  useProblemReportsEnabled,
} from '../../modules/diagnostics/openProblemReport';

/**
 * "Report this problem" beside Retry on a player error, only while the server
 * accepts reports from this sign-in.
 */
const ReportProblemButton: React.FC<{ className?: string }> = ({ className }) => {
  const enabled = useProblemReportsEnabled();
  if (!enabled) return null;
  return (
    <button
      type="button"
      onClick={() => openProblemReport('player_error')}
      className={
        className ??
        'min-h-11 rounded-md px-3 text-sm text-pearl-300 underline hover:text-pearl-100 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-crimson-400'
      }
    >
      {t`Report this problem`}
    </button>
  );
};

export default ReportProblemButton;
