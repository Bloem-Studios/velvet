import React, { useState } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { t } from '@lingui/core/macro';

import { getFormattingLocale } from '../../i18n/formattingLocale';
import { SettingsCard, SettingsRow } from './SettingsControls';

import { queryKeys } from '../../platform/query/keys';
import {
  accountListKey,
  readingFor,
  useAccountKey,
  useAccountQueries,
  type AccountKey,
} from '../../platform/query/accountQueries';
import { captureAccount } from '../../modules/user-data/accountState';
import {
  openProblemReport,
  useProblemReportsEnabled,
} from '../../modules/diagnostics/openProblemReport';

const loadSdk = () => import('../../platform/velvet/problemReportsSdk');
const SENT_ROOT = queryKeys.ownProblemReportsRoot();

// The account's sent reports, keyed by the account and its epoch, read only for it.
const sentReportsQuery = (account: AccountKey) => ({
  queryKey: accountListKey(SENT_ROOT, account),
  queryFn: readingFor(account, async (token) => (await loadSdk()).listOwnProblemReports(token)),
});

const formatDate = (value: string) => {
  try {
    return new Date(value).toLocaleDateString(getFormattingLocale(), { dateStyle: 'medium' });
  } catch {
    return value;
  }
};

/**
 * Settings → Help: "Report a problem" and the reports this account sent, each by its
 * reference code, which the person can delete. Shown only while the server accepts reports from
 * this sign-in.
 */
const HelpSettings: React.FC = () => (useProblemReportsEnabled() ? <HelpSection /> : null);

// Only mounted while reports are enabled, so pages without a query client never reach it.
const HelpSection: React.FC = () => {
  const queryClient = useQueryClient();
  const account = useAccountKey();
  useAccountQueries(SENT_ROOT);
  const [showSent, setShowSent] = useState(false);
  const sent = useQuery({ ...sentReportsQuery(account), enabled: showSent && !!account.subject });
  const remove = useMutation({
    // The account is the one the person was signed in as when they chose Delete.
    mutationFn: async ({
      token,
      referenceCode,
    }: {
      token: ReturnType<typeof captureAccount>;
      referenceCode: string;
    }) => (await loadSdk()).deleteOwnProblemReport(token, referenceCode),
    onSettled: () => queryClient.invalidateQueries({ queryKey: SENT_ROOT }),
  });

  return (
    <SettingsCard>
      <SettingsRow className="flex min-h-[44px] items-center justify-between gap-4">
        <div>
          <p className="text-sm text-pearl-200">{t`Report a problem`}</p>
          <p className="mt-0.5 text-xs text-pearl-500">
            {t`Send what went wrong to your server's administrator. You see everything before it's sent, and it goes nowhere else.`}
          </p>
        </div>
        <button
          type="button"
          onClick={() => openProblemReport('settings')}
          className="min-h-11 shrink-0 rounded-md bg-noir-800 px-4 text-sm text-pearl-100 transition-colors hover:bg-noir-700 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-crimson-400"
        >
          {t`Report a problem…`}
        </button>
      </SettingsRow>
      <SettingsRow>
        <button
          type="button"
          aria-expanded={showSent}
          aria-controls="sent-problem-reports"
          onClick={() => setShowSent((value) => !value)}
          className="min-h-11 text-sm text-pearl-300 underline hover:text-pearl-100"
        >
          {showSent ? t`Hide sent reports` : t`Sent reports`}
        </button>
        {showSent ? (
          <div id="sent-problem-reports" className="mt-2">
            {sent.isLoading ? (
              <p role="status" className="text-xs text-pearl-500">
                {t`Loading sent reports…`}
              </p>
            ) : sent.isError ? (
              <p role="alert" className="text-xs text-crimson-300">
                {t`Sent reports couldn't be loaded.`}
              </p>
            ) : sent.data && sent.data.length > 0 ? (
              <ul className="divide-y divide-noir-700" aria-label={t`Sent reports`}>
                {sent.data.map((report) => (
                  <li
                    key={report.referenceCode}
                    className="flex min-h-[44px] items-center justify-between gap-3 py-2"
                  >
                    <div className="min-w-0">
                      <p className="font-mono text-sm text-pearl-100">{report.referenceCode}</p>
                      <p className="text-xs text-pearl-500">
                        {t`Sent ${formatDate(report.createdAt)}, deleted ${formatDate(report.expiresAt)}`}
                      </p>
                    </div>
                    <button
                      type="button"
                      disabled={remove.isPending}
                      onClick={() => {
                        const token = captureAccount();
                        if (window.confirm(t`Delete report ${report.referenceCode}?`))
                          remove.mutate({ token, referenceCode: report.referenceCode });
                      }}
                      aria-label={t`Delete report ${report.referenceCode}`}
                      className="min-h-11 shrink-0 rounded-md px-3 text-sm text-crimson-300 hover:bg-noir-800 disabled:opacity-50"
                    >
                      {t`Delete`}
                    </button>
                  </li>
                ))}
              </ul>
            ) : (
              <p className="text-xs text-pearl-500">{t`You haven't sent any reports.`}</p>
            )}
            {remove.isError ? (
              <p role="alert" className="mt-2 text-xs text-crimson-300">
                {t`The report couldn't be deleted. Try again.`}
              </p>
            ) : null}
          </div>
        ) : null}
      </SettingsRow>
    </SettingsCard>
  );
};

export default HelpSettings;
