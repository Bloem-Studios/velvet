import { describe, expect, it } from 'vitest';

import { VelvetSdkError } from '../../../platform/velvet/sdkTransport';
import { isUserDataUnavailableForPrincipal } from '../userDataAvailability';

const sdkError = (status: number, code?: string) =>
  new VelvetSdkError('refused', code, { status, method: 'GET' });

describe('isUserDataUnavailableForPrincipal', () => {
  it('recognizes Core refusing home rails for this principal', () => {
    expect(isUserDataUnavailableForPrincipal(sdkError(403, 'command_forbidden'))).toBe(true);
  });
  it('recognizes only the specific unavailable user-data response among 503s', () => {
    expect(isUserDataUnavailableForPrincipal(sdkError(503, 'user_data_unavailable'))).toBe(true);
    expect(isUserDataUnavailableForPrincipal(sdkError(503, 'service_unavailable'))).toBe(false);
  });

  it('does not treat outages, other refusals or plain errors as unavailable user data', () => {
    expect(isUserDataUnavailableForPrincipal(sdkError(503, 'service_unavailable'))).toBe(false);
    expect(isUserDataUnavailableForPrincipal(sdkError(401, 'unauthenticated'))).toBe(false);
    expect(isUserDataUnavailableForPrincipal(sdkError(403))).toBe(false);
    expect(
      isUserDataUnavailableForPrincipal(new Error('Velvet Server could not be reached.'))
    ).toBe(false);
    expect(isUserDataUnavailableForPrincipal(null)).toBe(false);
  });
});
