import { infiniteQueryOptions, queryOptions, type QueryClient } from '@tanstack/react-query';

import {
  deleteAllProblemReports,
  deleteProblemReport,
  downloadProblemReport,
  getProblemReport,
  getProblemReportPart,
  listProblemReports,
  putProblemReportSettings,
  type ProblemReportDetail,
  type ProblemReportPage,
  type ProblemReportPartName,
  type ProblemReportSettings,
  type ProblemReportSnapshotSection,
} from '../velvet/generated';
import { queryKeys } from '../query/keys';
import { readingFor, type AccountKey } from '../query/accountQueries';
import type { AccountToken } from '../../modules/user-data/accountState';
import { defineAdminMutation } from './adminMutation';

// Administrator access to problem reports. Every read, download and delete is
// audited by Core. Nothing here is persisted in the browser, every read is made for the
// administrator's own account (an answer for another is refused) and keyed by it, and the page
// drops every one of these queries when it closes, so a later demotion leaves nothing readable.
export type {
  ProblemReportDetail,
  ProblemReportPage,
  ProblemReportPartName,
  ProblemReportSettings,
  ProblemReportSnapshotSection,
};

export const ADMIN_PROBLEM_REPORTS_ROOT = queryKeys.adminProblemReportsRoot();
const PAGE_SIZE = 100;
const loadSdk = () => import('../velvet/problemReportsSdk');

export const problemReportsQuery = (account: AccountKey) =>
  infiniteQueryOptions({
    queryKey: queryKeys.adminProblemReportPages(account.subject, account.epoch),
    initialPageParam: null as string | null,
    queryFn: ({ pageParam }) =>
      readingFor(account, async (token) =>
        (await loadSdk()).callProblemReportsFor(token, (options) =>
          listProblemReports({
            ...options,
            query: { limit: PAGE_SIZE, ...(pageParam ? { cursor: pageParam } : {}) },
            throwOnError: true,
          })
        )
      )(),
    getNextPageParam: (page: ProblemReportPage) => page.nextCursor ?? undefined,
  });

export const problemReportQuery = (account: AccountKey, reportId: string) =>
  queryOptions({
    queryKey: queryKeys.adminProblemReport(account.subject, account.epoch, reportId),
    queryFn: readingFor(account, async (token) =>
      (await loadSdk()).callProblemReportsFor(token, (options) =>
        getProblemReport({ ...options, path: { reportId }, throwOnError: true })
      )
    ),
  });

/** A JSON part, as pretty text. */
export const problemReportTextPartQuery = (
  account: AccountKey,
  reportId: string,
  part: ProblemReportPartName
) =>
  queryOptions({
    queryKey: queryKeys.adminProblemReportPart(account.subject, account.epoch, reportId, part),
    queryFn: readingFor(account, async (token) => {
      const value = await (
        await loadSdk()
      ).callProblemReportsFor(token, (options) =>
        getProblemReportPart({ ...options, path: { reportId, part }, throwOnError: true })
      );
      return JSON.stringify(value, null, 2);
    }),
  });

/** The screenshot, as a Blob the page shows through an object URL it revokes. */
export const readProblemReportScreenshot = async (
  token: AccountToken,
  reportId: string
): Promise<Blob> =>
  (await loadSdk()).callProblemReportsFor(token, (options) =>
    getProblemReportPart({
      ...options,
      path: { reportId, part: 'screenshot' },
      parseAs: 'blob',
      throwOnError: true,
    })
  ) as unknown as Promise<Blob>;

/** Saves the bundle zip with the chosen server sections. */
export const downloadProblemReportBundle = async (
  token: AccountToken,
  reportId: string,
  referenceCode: string,
  sections: ProblemReportSnapshotSection[]
): Promise<void> => {
  const blob = (await (
    await loadSdk()
  ).callProblemReportsFor(token, (options) =>
    downloadProblemReport({
      ...options,
      path: { reportId },
      query: { sections },
      parseAs: 'blob',
      throwOnError: true,
    })
  )) as unknown as Blob;
  const href = URL.createObjectURL(blob);
  const link = window.document.createElement('a');
  link.href = href;
  link.download = `velvet-report-${referenceCode.toLowerCase()}.zip`;
  link.click();
  setTimeout(() => URL.revokeObjectURL(href), 0);
};

/** Drops every administrator problem-report query (the page closed, or access ended). */
export const forgetProblemReportAdminQueries = (client: QueryClient): void => {
  void client.cancelQueries({ queryKey: ADMIN_PROBLEM_REPORTS_ROOT });
  client.removeQueries({ queryKey: ADMIN_PROBLEM_REPORTS_ROOT });
};

export const deleteProblemReportMutation = defineAdminMutation<
  void,
  { token: AccountToken; reportId: string }
>({
  mutationFn: async ({ token, reportId }) => {
    await (
      await loadSdk()
    ).callProblemReportsFor(token, (options) =>
      deleteProblemReport({ ...options, path: { reportId }, throwOnError: true })
    );
  },
  onSuccess: (client) => client.invalidateQueries({ queryKey: ADMIN_PROBLEM_REPORTS_ROOT }),
});

export const deleteAllProblemReportsMutation = defineAdminMutation<number, { token: AccountToken }>(
  {
    mutationFn: async ({ token }) =>
      (
        await (
          await loadSdk()
        ).callProblemReportsFor(token, (options) =>
          deleteAllProblemReports({ ...options, throwOnError: true })
        )
      ).deleted,
    onSuccess: (client) => client.invalidateQueries({ queryKey: ADMIN_PROBLEM_REPORTS_ROOT }),
  }
);

export const saveProblemReportSettingsMutation = defineAdminMutation<
  ProblemReportSettings,
  { token: AccountToken; settings: ProblemReportSettings }
>({
  mutationFn: async ({ token, settings }) =>
    (await loadSdk()).callProblemReportsFor(token, (options) =>
      putProblemReportSettings({ ...options, body: settings, throwOnError: true })
    ),
  onSuccess: async (client) => {
    const { refreshProblemReportStatus } =
      await import('../../modules/diagnostics/openProblemReport');
    await Promise.all([
      client.invalidateQueries({ queryKey: ADMIN_PROBLEM_REPORTS_ROOT }),
      refreshProblemReportStatus(),
    ]);
  },
});
