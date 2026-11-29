import { fireEvent, screen, waitFor } from '@testing-library/react';
import { beforeEach, describe, expect, it, vi, type Mock } from 'vitest';
import { observeOfflineAccount } from '../modules/user-data/accountSync';

// The one personalization PIN flow every control that switches personalization back on shares.
// Each surface's test file mocks its own providers and passes how to show its
// switch; the cases here run against the real hook, the generated SDK and a stubbed fetch.

const STATUS = '/api/v1/account/personalization-pin';
const VERIFY = '/api/v1/account/personalization-pin/verify';

type Reply = { status: number; raw?: string; body?: unknown; headers?: Record<string, string> };
type Answer = Reply | Error | Promise<Reply>;

// An answer the test releases later, to change the signed-in account while a request is pending.
const deferred = () => {
  let release: (reply: Reply) => void = () => undefined;
  const answer = new Promise<Reply>((resolve) => {
    release = resolve;
  });
  return { answer, release: (reply: Reply) => release(reply) };
};
const ALICE = 'oidc\0https://issuer.example\0alice';
const BOB = 'oidc\0https://issuer.example\0bob';
const devicePersonalizationRecords = () =>
  Object.keys(localStorage).filter(
    (key) =>
      key.startsWith('personalizationUnlocked') || key.startsWith('personalizationPinRequired')
  );

export interface PersonalizationPinSurface {
  // Renders the surface with personalization off and shows its switch.
  showSwitch: () => Promise<void>;
  // The switch's accessible name.
  switchName: string;
  setRecommendationMode: Mock;
  // The mode switching on is expected to choose.
  enabledMode: 'account' | 'local';
}

const json = (status: number, body: unknown, headers: Record<string, string> = {}): Reply => ({
  status,
  body,
  headers,
});
const apiError = (status: number, code: string, headers: Record<string, string> = {}): Reply =>
  json(status, { error: { code, message: code, requestId: 'request-1' } }, headers);

export const describePersonalizationPinFlow = (
  name: string,
  surface: () => PersonalizationPinSurface
) =>
  describe(`${name}: turning personalization back on`, () => {
    let replies: Record<string, Answer[]>;
    let verifyBodies: unknown[];
    let current: PersonalizationPinSurface;

    beforeEach(() => {
      // This tab knows its account: signed-out use, where the switch unlocks the base bucket.
      localStorage.clear();
      observeOfflineAccount(null);
      current = surface();
      verifyBodies = [];
      replies = { [STATUS]: [], [VERIFY]: [] };
      vi.stubGlobal(
        'fetch',
        vi.fn(async (input: RequestInfo | URL) => {
          const request = input instanceof Request ? input : new Request(String(input));
          const path = new URL(request.url).pathname;
          if (!(path in replies)) return new Response(null, { status: 404 });
          if (path === VERIFY) verifyBodies.push(await request.json());
          const reply = await replies[path].shift();
          if (!reply) throw new Error(`unexpected request ${request.method} ${path}`);
          if (reply instanceof Error) throw reply;
          return new Response(reply.raw ?? JSON.stringify(reply.body), {
            status: reply.status,
            headers: { 'Content-Type': 'application/json', ...reply.headers },
          });
        })
      );
    });

    const toggle = async () => {
      await current.showSwitch();
      fireEvent.click(screen.getByRole('switch', { name: current.switchName }));
    };

    const submitPin = async (pin: string) => {
      fireEvent.change(await screen.findByLabelText('Personalization PIN'), {
        target: { value: pin },
      });
      fireEvent.click(screen.getByRole('button', { name: 'OK' }));
    };

    const expectUnchanged = async (message: string) => {
      expect(await screen.findByRole('alert')).toHaveTextContent(message);
      expect(current.setRecommendationMode).not.toHaveBeenCalled();
    };

    it('skips the prompt only when Core answers required: false', async () => {
      replies[STATUS].push(json(200, { required: false }));
      await toggle();
      await waitFor(() =>
        expect(current.setRecommendationMode).toHaveBeenCalledWith(
          current.enabledMode,
          expect.objectContaining({ subject: null }),
          { unlockPersonalization: true }
        )
      );
      expect(screen.queryByLabelText('Personalization PIN')).toBeNull();
      expect(verifyBodies).toEqual([]);
    });

    it.each([
      ['an empty object', json(200, {})],
      ['a null flag', json(200, { required: null })],
      ['a string flag', json(200, { required: 'false' })],
      ['an array', json(200, [])],
      ['a body that is not JSON', { status: 200, raw: 'not json' }],
      ['a server error', apiError(500, 'internal_error')],
    ])('neither prompts nor switches on after %s from the status', async (_case, reply) => {
      replies[STATUS].push(reply);
      await toggle();
      await expectUnchanged('Couldn’t check your PIN. Try again.');
      expect(screen.queryByLabelText('Personalization PIN')).toBeNull();
    });

    it('announces an incorrect PIN and sends it trimmed', async () => {
      replies[STATUS].push(json(200, { required: true }));
      replies[VERIFY].push(json(200, { valid: false }));
      await toggle();
      await submitPin(' 123456 ');
      await expectUnchanged('Incorrect PIN. Please try again.');
      expect(verifyBodies).toEqual([{ pin: '123456' }]);
      expect(screen.getByLabelText('Personalization PIN')).toHaveValue('');
    });

    it('switches on after valid: true', async () => {
      replies[STATUS].push(json(200, { required: true }));
      replies[VERIFY].push(json(200, { valid: true }));
      await toggle();
      await submitPin('2468');
      await waitFor(() =>
        expect(current.setRecommendationMode).toHaveBeenCalledWith(
          current.enabledMode,
          expect.objectContaining({ subject: null }),
          { unlockPersonalization: true }
        )
      );
      await waitFor(() => expect(screen.queryByLabelText('Personalization PIN')).toBeNull());
    });

    it.each([
      ['a string valid', json(200, { valid: 'false' })],
      ['a string true', json(200, { valid: 'true' })],
      ['a numeric valid', json(200, { valid: 1 })],
      ['an empty object', json(200, {})],
      ['a body that is not JSON', { status: 200, raw: '<html>' }],
      ['a 409 without its code', apiError(409, 'conflict')],
      ['a server error', apiError(500, 'internal_error')],
    ])('does not switch on after %s from verify', async (_case, reply) => {
      replies[STATUS].push(json(200, { required: true }));
      replies[VERIFY].push(reply);
      await toggle();
      await submitPin('2468');
      await expectUnchanged('Couldn’t check your PIN. Try again.');
    });

    it('says how long to wait once incorrect PINs are rate limited', async () => {
      replies[STATUS].push(json(200, { required: true }));
      replies[VERIFY].push(
        apiError(429, 'personalization_pin_rate_limited', { 'Retry-After': '120' })
      );
      await toggle();
      await submitPin('0000');
      await expectUnchanged('Too many incorrect PINs. Try again in 2 minutes.');
    });

    it('switches on after a not-configured verify only once the status says no PIN', async () => {
      replies[STATUS].push(json(200, { required: true }), json(200, { required: false }));
      replies[VERIFY].push(apiError(409, 'personalization_pin_not_configured'));
      await toggle();
      await submitPin('2468');
      await waitFor(() =>
        expect(current.setRecommendationMode).toHaveBeenCalledWith(
          current.enabledMode,
          expect.objectContaining({ subject: null }),
          { unlockPersonalization: true }
        )
      );
    });

    it('stays off when a not-configured verify meets a status that still requires a PIN', async () => {
      replies[STATUS].push(json(200, { required: true }), json(200, { required: true }));
      replies[VERIFY].push(apiError(409, 'personalization_pin_not_configured'));
      await toggle();
      await submitPin('2468');
      await expectUnchanged('Couldn’t check your PIN. Try again.');
    });

    it('asks for a fresh sign-in when the session is gone', async () => {
      replies[STATUS].push(apiError(401, 'authentication_required'));
      await toggle();
      await expectUnchanged('Sign in again to turn personalization back on.');
      expect(screen.queryByLabelText('Personalization PIN')).toBeNull();
    });

    it('reports an unreachable server without switching on', async () => {
      replies[STATUS].push(new TypeError('Failed to fetch'));
      await toggle();
      await expectUnchanged('Couldn’t reach the server. Check your connection and try again.');
    });

    // A check's answer counts only for the account that started it.
    const expectDropped = async (pending: Promise<unknown>) => {
      await pending;
      await new Promise((resolve) => setTimeout(resolve, 20));
      expect(current.setRecommendationMode).not.toHaveBeenCalled();
      expect(
        devicePersonalizationRecords().filter((key) => key.startsWith('personalizationUnlocked'))
      ).toEqual([]);
      expect(screen.queryByRole('alert')).toBeNull();
    };

    it.each([
      ['signing out', () => observeOfflineAccount(null)],
      ['switching to another account', () => observeOfflineAccount(BOB, 'b'.repeat(64))],
    ])('drops a valid PIN answered after %s', async (_change, changeAccount) => {
      observeOfflineAccount(ALICE, 'a'.repeat(64));
      replies[STATUS].push(json(200, { required: true }));
      const verify = deferred();
      replies[VERIFY].push(verify.answer);
      await toggle();
      await submitPin('2468');
      await waitFor(() => expect(verifyBodies).toEqual([{ pin: '2468' }]));

      changeAccount();
      verify.release(json(200, { valid: true }));

      await expectDropped(verify.answer);
      await waitFor(() => expect(screen.queryByLabelText('Personalization PIN')).toBeNull());
    });

    it('drops a PIN status answered after switching to another account', async () => {
      observeOfflineAccount(ALICE, 'a'.repeat(64));
      const status = deferred();
      replies[STATUS].push(status.answer);
      await toggle();
      await new Promise((resolve) => setTimeout(resolve, 20));

      observeOfflineAccount(BOB, 'b'.repeat(64));
      status.release(json(200, { required: false }));

      await expectDropped(status.answer);
      // Nothing was recorded for either account from the stale answer.
      expect(devicePersonalizationRecords()).toEqual([]);
      expect(screen.queryByLabelText('Personalization PIN')).toBeNull();
    });
  });
