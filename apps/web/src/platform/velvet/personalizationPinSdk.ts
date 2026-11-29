import { getPersonalizationPinStatus, verifyPersonalizationPin } from './generated';
import { callVelvetSdk, VelvetSdkError } from './sdkTransport';

// The deployment-wide personalization PIN lives in Velvet Core configuration. It is a client
// deterrent against a casual viewer switching personalization back on, not an access boundary.
// Every answer is validated at runtime and anything unexpected fails closed: personalization is
// switched on only after `required: false` or `valid: true`.

export type PersonalizationPinCheck =
  | { outcome: 'valid' }
  | { outcome: 'invalid' }
  // 409 personalization_pin_not_configured: re-read the status before switching on.
  | { outcome: 'notConfigured' }
  | { outcome: 'rateLimited'; retryAfterMs?: number };

// A 2xx answer whose body is not the published shape.
export class PersonalizationPinResponseError extends Error {
  constructor() {
    super('Velvet Server returned an unexpected personalization PIN answer.');
    this.name = 'PersonalizationPinResponseError';
  }
}

const booleanField = (value: unknown, field: string): boolean => {
  if (typeof value !== 'object' || value === null || Array.isArray(value))
    throw new PersonalizationPinResponseError();
  const flag = (value as Record<string, unknown>)[field];
  if (typeof flag !== 'boolean') throw new PersonalizationPinResponseError();
  return flag;
};

// readPersonalizationPinRequired is true or false exactly as Core said; any other answer throws.
export const readPersonalizationPinRequired = async (): Promise<boolean> =>
  booleanField(
    await callVelvetSdk(() => getPersonalizationPinStatus({ throwOnError: true })),
    'required'
  );

// checkPersonalizationPin answers the PIN outcomes the prompt shows; a malformed answer throws a
// PersonalizationPinResponseError and any other failure a VelvetSdkError (or a transport error).
export const checkPersonalizationPin = async (pin: string): Promise<PersonalizationPinCheck> => {
  let data: unknown;
  try {
    data = await callVelvetSdk(() =>
      verifyPersonalizationPin({ body: { pin }, throwOnError: true })
    );
  } catch (error) {
    if (error instanceof VelvetSdkError) {
      if (error.status === 409 && error.code === 'personalization_pin_not_configured')
        return { outcome: 'notConfigured' };
      if (error.status === 429) return { outcome: 'rateLimited', retryAfterMs: error.retryAfterMs };
    }
    throw error;
  }
  return { outcome: booleanField(data, 'valid') ? 'valid' : 'invalid' };
};
