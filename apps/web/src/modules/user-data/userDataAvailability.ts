import { VelvetSdkError } from '../../platform/velvet/sdkTransport';

export const isUnavailableUserDataResponse = (error: unknown): boolean =>
  error instanceof VelvetSdkError && error.status === 503 && error.code === 'user_data_unavailable';

/**
 * True when Velvet Server answered a user-data read (Continue, Favorites) by saying this
 * signed-in principal has no user data here, as opposed to the rails simply being empty.
 *
 * Device principals with OIDC configured are refused with 403. An unavailable
 * plugin or pending legacy handoff uses the specific 503 user_data_unavailable.
 */
export const isUserDataUnavailableForPrincipal = (error: unknown): boolean =>
  error instanceof VelvetSdkError &&
  ((error.status === 403 && error.code === 'command_forbidden') ||
    isUnavailableUserDataResponse(error));
