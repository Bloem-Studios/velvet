import { t } from '@lingui/core/macro';
import React from 'react';

interface AdminErrorNoticeProps {
  summary: string;
  detail?: string | null;
  compact?: boolean;
}

const AdminErrorNotice: React.FC<AdminErrorNoticeProps> = ({ summary, detail, compact = false }) => (
  <div
    role="alert"
    className={
      compact
        ? 'text-xs text-crimson-300'
        : 'rounded-md border border-crimson-800 bg-crimson-950/30 px-3 py-2 text-sm text-crimson-200'
    }
  >
    <p>{summary}</p>
    {detail ? (
      <details className="mt-1 text-pearl-400">
        <summary className="min-h-11 cursor-pointer py-2 text-xs font-medium text-pearl-300">
          {t`Technical details`}
        </summary>
        <p className="break-words pb-1 font-mono text-xs">{detail}</p>
      </details>
    ) : null}
  </div>
);

export default AdminErrorNotice;
