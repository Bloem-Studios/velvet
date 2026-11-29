import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { VelvetSdkError } from '../velvetSdkError';
import {
  AccountChangedError,
  accountCurrent,
  captureAccount,
  observeOfflineAccount,
  type AccountToken,
} from '../../../modules/user-data/accountState';

const generated = vi.hoisted(() => ({
  createProblemReport: vi.fn(),
  uploadProblemReportPart: vi.fn(),
  finishProblemReport: vi.fn(),
  getProblemReportStatus: vi.fn(),
  listOwnProblemReports: vi.fn(),
  deleteOwnProblemReport: vi.fn(),
}));
vi.mock('../generated', () => generated);
vi.mock('../sdkTransport', async () => {
  const { VelvetSdkError: SdkError } = await import('../velvetSdkError');
  return {
    VelvetSdkError: SdkError,
    accountBoundOptions: (bound: { signal: AbortSignal; ensureCurrent: () => void }) => ({
      signal: bound.signal,
      fetch: (input: RequestInfo | URL, init?: RequestInit) => {
        bound.ensureCurrent();
        return globalThis.fetch(input, init);
      },
    }),
    callVelvetSdkWithResponse: async <T>(request: () => Promise<T>) => request(),
  };
});
vi.mock('../../../modules/user-data/clearGenerations', () => ({
  accountBoundRequest: (token: AccountToken) => ({
    signal: token.signal,
    ensureCurrent: () => {
      if (!accountCurrent(token)) throw new AccountChangedError();
    },
    expectedAccount: () => `${token.subject?.slice(-1)}`.repeat(64),
  }),
  answeredForAccount: (_token: AccountToken, response: Response) =>
    response.headers.get('Velvet-Account') === 'a'.repeat(64),
}));

import {
  ProblemReportDestinationError,
  sendProblemReport,
  submissionFingerprint,
  type ProblemReportUpload,
} from '../problemReportsSdk';

type Options = { fetch: typeof fetch };
let answeredFor = 'a'.repeat(64);
let requests: Request[] = [];

// Each generated call sends through the options' fetch, as the real client does.
const answering =
  (path: (call: Record<string, any>) => string, data: (call: Record<string, any>) => unknown) =>
  async (call: Options & Record<string, any>) => {
    const response = await call.fetch(`${window.location.origin}${path(call)}`, { method: 'POST' });
    return { data: data(call), response };
  };

beforeEach(() => {
  observeOfflineAccount('oidc\0https://issuer.example\0alice', 'a'.repeat(64));
  answeredFor = 'a'.repeat(64);
  requests = [];
  vi.stubGlobal('fetch', async (input: RequestInfo | URL, init?: RequestInit) => {
    const request = new Request(input, init);
    requests.push(request);
    return new Response('{}', { headers: { 'Velvet-Account': answeredFor } });
  });
  generated.createProblemReport.mockImplementation(
    answering(
      () => '/api/v1/problem-reports',
      () => ({
        id: 'report-1',
        referenceCode: 'VLV-7K2M-9QXD',
        chunkBytes: 4,
        receiveBy: '',
        parts: [],
      })
    )
  );
  generated.uploadProblemReportPart.mockImplementation(
    answering(
      (call) => `/api/v1/problem-reports/report-1/parts/${call.path.part}`,
      (call) => ({ part: call.path.part, receivedBytes: call.query.offset + call.body.size })
    )
  );
  generated.finishProblemReport.mockImplementation(
    answering(
      () => '/api/v1/problem-reports/report-1/finish',
      () => ({ referenceCode: 'VLV-7K2M-9QXD' })
    )
  );
  generated.deleteOwnProblemReport.mockImplementation(
    answering(
      (call) => `/api/v1/problem-reports/${call.path.referenceCode}`,
      () => undefined
    )
  );
});

afterEach(() => {
  vi.unstubAllGlobals();
  vi.clearAllMocks();
});

const submission = (logs = '0123456789') => ({
  description: 'd',
  appVersion: '1.0',
  parts: { logs: new Blob([logs]), device: new Blob(['{}']) },
});

describe('sendProblemReport', () => {
  it('declares sizes, sends each part in server-sized chunks at their offsets, then finishes', async () => {
    const progress: number[] = [];
    await sendProblemReport(captureAccount(), submission(), { current: null }, (sent) =>
      progress.push(sent)
    );
    expect(generated.createProblemReport.mock.calls[0][0].body).toEqual({
      description: 'd',
      platform: 'web',
      appVersion: '1.0',
      parts: { logs: 10, device: 2 },
      expectedAccount: 'e'.repeat(64),
    });
    expect(
      generated.uploadProblemReportPart.mock.calls.map(([call]) => [
        call.path.part,
        call.query.offset,
      ])
    ).toEqual([
      ['logs', 0],
      ['logs', 4],
      ['logs', 8],
      ['device', 0],
    ]);
    expect(progress.at(-1)).toBe(12);
  });

  it('follows no redirect on any report request', async () => {
    await sendProblemReport(captureAccount(), submission(), { current: null });
    expect(requests.length).toBeGreaterThan(0);
    for (const request of requests) expect(request.redirect).toBe('error');
  });

  it('sends nowhere but this page’s own origin', async () => {
    generated.createProblemReport.mockImplementationOnce(async (call: Options) => {
      const response = await call.fetch('https://elsewhere.example/api/v1/problem-reports');
      return { data: {}, response };
    });
    await expect(
      sendProblemReport(captureAccount(), submission(), { current: null })
    ).rejects.toBeInstanceOf(ProblemReportDestinationError);
    expect(requests).toEqual([]);
  });

  it('refuses an answer Core made for another account', async () => {
    answeredFor = 'b'.repeat(64);
    await expect(
      sendProblemReport(captureAccount(), submission(), { current: null })
    ).rejects.toBeInstanceOf(AccountChangedError);
  });

  it('sends nothing more once the account that wrote it is gone', async () => {
    const token = captureAccount();
    generated.uploadProblemReportPart.mockImplementationOnce(
      async (call: Options & Record<string, any>) => {
        const response = await call.fetch(`${window.location.origin}/api/v1/x`);
        observeOfflineAccount('oidc\0https://issuer.example\0bob', 'b'.repeat(64));
        return { data: { receivedBytes: 4 }, response };
      }
    );
    await expect(sendProblemReport(token, submission(), { current: null })).rejects.toBeInstanceOf(
      AccountChangedError
    );
    expect(generated.finishProblemReport).not.toHaveBeenCalled();
  });

  it('resumes the same upload after a lost answer instead of starting another report', async () => {
    const upload: { current: ProblemReportUpload | null } = { current: null };
    generated.uploadProblemReportPart.mockRejectedValueOnce(new TypeError('network'));
    await expect(sendProblemReport(captureAccount(), submission(), upload)).rejects.toThrow(
      'network'
    );
    expect(upload.current?.id).toBe('report-1');
    await sendProblemReport(captureAccount(), submission(), upload);
    expect(generated.createProblemReport).toHaveBeenCalledTimes(1);
    expect(generated.finishProblemReport).toHaveBeenCalledTimes(1);
  });

  it('resumes where the server says a part ends', async () => {
    generated.uploadProblemReportPart.mockRejectedValueOnce(
      new VelvetSdkError(
        'offset',
        'problem_report_offset_mismatch',
        { status: 409, method: 'PUT' },
        {
          receivedBytes: 4,
        }
      )
    );
    await sendProblemReport(captureAccount(), submission('01234567'), { current: null });
    const logs = generated.uploadProblemReportPart.mock.calls.filter(
      ([call]) => call.path.part === 'logs'
    );
    expect(logs.map(([call]) => call.query.offset)).toEqual([0, 4]);
  });

  it('starts over only when the server no longer has the upload', async () => {
    const upload: { current: ProblemReportUpload | null } = {
      current: {
        id: 'gone',
        referenceCode: 'c',
        chunkBytes: 4,
        fingerprint: await submissionFingerprint(submission()),
        received: {},
      },
    };
    generated.uploadProblemReportPart.mockRejectedValueOnce(
      new VelvetSdkError('expired', 'problem_report_expired', { status: 410, method: 'PUT' })
    );
    await expect(sendProblemReport(captureAccount(), submission(), upload)).rejects.toBeInstanceOf(
      VelvetSdkError
    );
    expect(upload.current).toBeNull();
  });

  it('names the account the report was written for on every send', async () => {
    await sendProblemReport(captureAccount(), submission(), { current: null });
    const pin = 'e'.repeat(64);
    expect(generated.createProblemReport.mock.calls[0][0].body.expectedAccount).toBe(pin);
    for (const [call] of generated.uploadProblemReportPart.mock.calls)
      expect(call.query.expectedAccount).toBe(pin);
    expect(generated.finishProblemReport.mock.calls[0][0].query).toEqual({ expectedAccount: pin });
  });

  it('retires the draft and checks the session when Core says it is another account', async () => {
    const { onProblemReportAccountRetired } =
      await import('../../../modules/diagnostics/problemReportAccount');
    const retired = vi.fn();
    const stop = onProblemReportAccountRetired(retired);
    const checks = vi.fn();
    window.addEventListener('velvet-account-check', checks);
    generated.createProblemReport.mockRejectedValueOnce(
      new VelvetSdkError('mismatch', 'account_mismatch', { status: 409, method: 'POST' })
    );
    await expect(
      sendProblemReport(captureAccount(), submission(), { current: null })
    ).rejects.toBeInstanceOf(AccountChangedError);
    expect(retired).toHaveBeenCalledTimes(1);
    expect(checks).toHaveBeenCalledTimes(1);
    window.removeEventListener('velvet-account-check', checks);
    stop();
  });

  it('keeps the upload when a finish outlived its lease, and the next Send finishes it', async () => {
    const upload: { current: ProblemReportUpload | null } = { current: null };
    generated.finishProblemReport.mockRejectedValueOnce(
      new VelvetSdkError('finishing', 'problem_report_finishing', { status: 409, method: 'POST' })
    );
    await expect(sendProblemReport(captureAccount(), submission(), upload)).rejects.toBeInstanceOf(
      VelvetSdkError
    );
    expect(upload.current?.id).toBe('report-1');
    const receipt = await sendProblemReport(captureAccount(), submission(), upload);
    expect(receipt.referenceCode).toBe('VLV-7K2M-9QXD');
    expect(generated.createProblemReport).toHaveBeenCalledTimes(1);
    expect(generated.finishProblemReport).toHaveBeenCalledTimes(2);
  });

  it('never sends what the person removed after a failed send: an edit is another report', async () => {
    const upload: { current: ProblemReportUpload | null } = { current: null };
    const first = {
      description: 'my screen at home',
      appVersion: '1.0',
      parts: { logs: new Blob(['0123']), screenshot: new Blob(['shot']) },
    };
    generated.uploadProblemReportPart.mockRejectedValueOnce(new TypeError('network'));
    await expect(sendProblemReport(captureAccount(), first, upload)).rejects.toThrow('network');
    const old = upload.current;
    expect(old?.id).toBe('report-1');
    // The person turns the screenshot off and rewrites the description, then sends again.
    generated.createProblemReport.mockClear();
    generated.uploadProblemReportPart.mockClear();
    generated.createProblemReport.mockImplementationOnce(
      answering(
        () => '/api/v1/problem-reports',
        () => ({ id: 'report-2', referenceCode: 'VLV-NEW2-0002', chunkBytes: 4, parts: [] })
      )
    );
    await sendProblemReport(
      captureAccount(),
      { description: 'it froze', appVersion: '1.0', parts: { logs: new Blob(['0123']) } },
      upload
    );
    expect(generated.deleteOwnProblemReport.mock.calls[0][0].path).toEqual({
      referenceCode: old?.referenceCode,
    });
    expect(generated.createProblemReport.mock.calls[0][0].body).toMatchObject({
      description: 'it froze',
      parts: { logs: 4 },
    });
    for (const [call] of generated.uploadProblemReportPart.mock.calls) {
      expect(call.path.reportId).not.toBe(old?.id);
      expect(call.path.part).not.toBe('screenshot');
    }
  });

  it('keeps the upload only while the server still can finish it', async () => {
    const failed = (status: number, code: string) =>
      new VelvetSdkError(code, code, { status, method: 'POST' });
    for (const [error, kept] of [
      [failed(410, 'problem_report_failed'), false],
      [failed(422, 'problem_report_invalid'), false],
      [failed(500, 'internal_error'), false],
      [failed(503, 'problem_reports_busy'), true],
    ] as const) {
      const upload: { current: ProblemReportUpload | null } = { current: null };
      generated.finishProblemReport.mockRejectedValueOnce(error);
      await expect(sendProblemReport(captureAccount(), submission(), upload)).rejects.toBe(error);
      expect(upload.current !== null, error.code).toBe(kept);
    }
  });

  it('never retries a create by itself', async () => {
    generated.createProblemReport.mockRejectedValue(new Error('network'));
    await expect(
      sendProblemReport(captureAccount(), submission(), { current: null })
    ).rejects.toThrow('network');
    expect(generated.createProblemReport).toHaveBeenCalledTimes(1);
    expect(generated.uploadProblemReportPart).not.toHaveBeenCalled();
  });
});
