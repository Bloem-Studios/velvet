import {
  createProblemReport,
  deleteOwnProblemReport as sdkDeleteOwnProblemReport,
  finishProblemReport,
  getProblemReportStatus,
  listOwnProblemReports as sdkListOwnProblemReports,
  uploadProblemReportPart,
  type OwnProblemReport,
  type ProblemReportPartName,
  type ProblemReportStatus,
} from './generated';
import {
  VelvetSdkError,
  accountBoundOptions,
  callVelvetSdkWithResponse,
  type VelvetSdkResponse,
} from './sdkTransport';
import { requestSessionCheck } from '../auth/accountCheck';
import {
  AccountChangedError,
  accountCurrent,
  type AccountToken,
} from '../../modules/user-data/accountState';

// Opt-in problem reports. A report goes only to this server, through its own gateway;
// nothing here sends anything unless a person pressed Send. Every call is made for the account
// the person acted as (`token`, captured synchronously when they acted): it is sent only while
// that account is the one signed in here, aborts with it, follows no redirect, goes only to this
// page's own origin, and its answer is kept only when Core answered for that account.
export type { OwnProblemReport, ProblemReportPartName, ProblemReportStatus };

/** A report request went somewhere other than this server; nothing was sent. */
export class ProblemReportDestinationError extends Error {
  constructor() {
    super('A problem report can only go to this server.');
    this.name = 'ProblemReportDestinationError';
  }
}

const loadGenerations = () => import('../../modules/user-data/clearGenerations');

/** What every report call is given: the bound transport, and the account the report is for. */
export interface ProblemReportCallOptions {
  signal?: AbortSignal;
  fetch: typeof fetch;
}

/**
 * Calls `send` for `token`'s account only, and returns its data (see above). `pin` is that
 * account's pin (expectedAccount), which every send names so Core refuses it for any other account
 * (409 account_mismatch, reported here as AccountChangedError). Admin calls use it too.
 */
export async function callProblemReportsFor<T>(
  token: AccountToken,
  send: (options: ProblemReportCallOptions, pin: string) => Promise<VelvetSdkResponse<T>>
): Promise<T> {
  if (!token.subject || !accountCurrent(token)) throw new AccountChangedError();
  const generations = await loadGenerations();
  const request = generations.accountBoundRequest(token);
  // Captured with the token: a later account never lends this call its pin.
  const pin = request.expectedAccount();
  const bound = accountBoundOptions(request);
  const boundFetch = bound.fetch ?? fetch;
  const options = {
    ...(bound.signal ? { signal: bound.signal } : {}),
    fetch: (input: RequestInfo | URL, init?: RequestInit) => {
      const outgoing = new Request(input, { ...init, redirect: 'error' });
      if (new URL(outgoing.url).origin !== window.location.origin)
        throw new ProblemReportDestinationError();
      return boundFetch(outgoing);
    },
  };
  let answer: { data: T; response: Response };
  try {
    answer = await callVelvetSdkWithResponse(() => send(options, pin));
  } catch (error) {
    if (error instanceof VelvetSdkError && error.code === 'account_mismatch') {
      // Core says the draft is not the signed-in account's: it is retired here at once (the sheet
      // closes with its draft, upload and screenshot) and the tab checks its session.
      const { retireProblemReportAccount } =
        await import('../../modules/diagnostics/problemReportAccount');
      retireProblemReportAccount();
      requestSessionCheck('account-change');
      throw new AccountChangedError();
    }
    throw error;
  }
  if (!accountCurrent(token) || !generations.answeredForAccount(token, answer.response))
    throw new AccountChangedError();
  return answer.data;
}

export const readProblemReportStatus = (token: AccountToken): Promise<ProblemReportStatus> =>
  callProblemReportsFor(token, (options) =>
    getProblemReportStatus({ ...options, throwOnError: true })
  );

export const listOwnProblemReports = async (token: AccountToken): Promise<OwnProblemReport[]> =>
  (
    await callProblemReportsFor(token, (options) =>
      sdkListOwnProblemReports({ ...options, throwOnError: true })
    )
  ).reports;

export const deleteOwnProblemReport = async (
  token: AccountToken,
  referenceCode: string
): Promise<void> => {
  await callProblemReportsFor(token, (options, expectedAccount) =>
    sdkDeleteOwnProblemReport({
      ...options,
      path: { referenceCode },
      query: { expectedAccount },
      throwOnError: true,
    })
  );
};

export interface ProblemReportSubmission {
  description: string;
  appVersion: string;
  /** Each part the person left switched on, already redacted. Parts switched off are absent. */
  parts: Partial<Record<ProblemReportPartName, Blob>>;
}

/**
 * An upload in progress, kept in memory by the sheet that started it so a send that failed (a
 * lost answer, a dropped connection) resumes the same report instead of starting another. It
 * belongs to exactly one submission (`fingerprint`): any change to the description, the parts
 * switched on or their bytes is another report.
 */
export interface ProblemReportUpload {
  id: string;
  referenceCode: string;
  chunkBytes: number;
  fingerprint: string;
  /** Bytes of each part the server has. */
  received: Partial<Record<ProblemReportPartName, number>>;
}

/**
 * A fingerprint of exactly what a submission sends: its description, app version, the parts
 * switched on and every byte of each, in order. Two 32-bit lanes (53 bits kept), computed here so
 * it works on a plain-HTTP origin too, where WebCrypto is not available.
 */
export async function submissionFingerprint(submission: ProblemReportSubmission): Promise<string> {
  let h1 = 0xdeadbeef;
  let h2 = 0x41c6ce57;
  const mix = (bytes: Uint8Array) => {
    for (let index = 0; index < bytes.length; index++) {
      h1 = Math.imul(h1 ^ bytes[index], 2654435761);
      h2 = Math.imul(h2 ^ bytes[index], 1597334677);
    }
  };
  const encoder = new TextEncoder();
  const entries = (Object.entries(submission.parts) as [ProblemReportPartName, Blob][]).sort(
    ([a], [b]) => (a < b ? -1 : a > b ? 1 : 0)
  );
  mix(
    encoder.encode(
      JSON.stringify([
        submission.description,
        submission.appVersion,
        entries.map(([name, blob]) => [name, blob.size]),
      ])
    )
  );
  for (const [, blob] of entries) mix(new Uint8Array(await blob.arrayBuffer()));
  h1 = Math.imul(h1 ^ (h1 >>> 16), 2246822507) ^ Math.imul(h2 ^ (h2 >>> 13), 3266489909);
  h2 = Math.imul(h2 ^ (h2 >>> 16), 2246822507) ^ Math.imul(h1 ^ (h1 >>> 13), 3266489909);
  return (4294967296 * (2097151 & h2) + (h1 >>> 0)).toString(36);
}

const RESUME_ATTEMPTS = 3;

const resumeOffset = (error: VelvetSdkError): number | undefined => {
  if (error.status !== 409 || error.code !== 'problem_report_offset_mismatch') return undefined;
  const received = (error.details as { receivedBytes?: unknown } | undefined)?.receivedBytes;
  return typeof received === 'number' ? received : undefined;
};

/**
 * The server no longer has this upload, so the next Send starts a new report: it expired or was
 * replaced (410, 404), or the server failed it (410 problem_report_failed, and a finish answered
 * 422 or 500, which fail it). A busy server (503) keeps it: the same finish is sent again.
 */
const uploadGone = (error: unknown, finishing: boolean): boolean =>
  error instanceof VelvetSdkError &&
  (error.status === 410 ||
    (error.status === 404 && error.code === 'problem_report_not_found') ||
    (finishing && (error.status === 422 || error.status === 500)));

/**
 * Sends one report for `token`'s account: create (unless `upload.current` already holds this
 * very submission's upload), every part in the server's chunk size from where the server is,
 * then finish. A finish is safe to send again: once received, the server answers the same
 * receipt. A create is never repeated by itself. An upload made for a submission the person has
 * since changed is discarded (and deleted on the server) before the new one starts, so nothing
 * they took out is ever sent.
 */
export async function sendProblemReport(
  token: AccountToken,
  submission: ProblemReportSubmission,
  upload: { current: ProblemReportUpload | null },
  onProgress?: (sentBytes: number, totalBytes: number) => void
): Promise<OwnProblemReport> {
  const entries = Object.entries(submission.parts) as [ProblemReportPartName, Blob][];
  const total = entries.reduce((sum, [, blob]) => sum + blob.size, 0);
  const fingerprint = await submissionFingerprint(submission);
  const stale = upload.current;
  if (stale && stale.fingerprint !== fingerprint) {
    upload.current = null;
    // Best effort: Core also replaces the account's unfinished upload on the next create.
    await deleteOwnProblemReport(token, stale.referenceCode).catch(() => undefined);
  }
  if (!upload.current) {
    const sizes = Object.fromEntries(entries.map(([name, blob]) => [name, blob.size]));
    const created = await callProblemReportsFor(token, (options, expectedAccount) =>
      createProblemReport({
        ...options,
        body: {
          description: submission.description,
          platform: 'web',
          appVersion: submission.appVersion || undefined,
          parts: sizes,
          expectedAccount,
        },
        throwOnError: true,
      })
    );
    upload.current = {
      id: created.id,
      referenceCode: created.referenceCode,
      chunkBytes: created.chunkBytes,
      fingerprint,
      received: {},
    };
  }
  const current = upload.current;
  const sent = () => entries.reduce((sum, [name]) => sum + (current.received[name] ?? 0), 0);
  onProgress?.(sent(), total);
  let finishing = false;
  try {
    for (const [name, blob] of entries) {
      let resumes = 0;
      while ((current.received[name] ?? 0) < blob.size) {
        const offset = current.received[name] ?? 0;
        const chunk = blob.slice(offset, offset + current.chunkBytes);
        try {
          const progress = await callProblemReportsFor(token, (options, expectedAccount) =>
            uploadProblemReportPart({
              ...options,
              path: { reportId: current.id, part: name },
              query: { offset, expectedAccount },
              body: chunk,
              throwOnError: true,
            })
          );
          current.received[name] = progress.receivedBytes;
          onProgress?.(sent(), total);
        } catch (error) {
          const received = error instanceof VelvetSdkError ? resumeOffset(error) : undefined;
          if (received === undefined || resumes++ >= RESUME_ATTEMPTS) throw error;
          current.received[name] = received;
        }
      }
    }
    finishing = true;
    return await callProblemReportsFor(token, (options, expectedAccount) =>
      finishProblemReport({
        ...options,
        path: { reportId: current.id },
        query: { expectedAccount },
        throwOnError: true,
      })
    );
  } catch (error) {
    // An upload the server no longer has starts over on the next Send.
    if (uploadGone(error, finishing)) upload.current = null;
    throw error;
  }
}
