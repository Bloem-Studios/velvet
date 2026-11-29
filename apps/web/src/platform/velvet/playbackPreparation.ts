import { VelvetSdkError } from './sdkTransport';

/**
 * Why a playback session could not be prepared, as far as the client can tell:
 *
 * - `conversion_failed`: the server ended a remux or transcode session (409 `playback_failed`).
 * - `session_failed`: the server ended a direct session (409 `playback_failed`).
 * - `no_response`: the request never got an answer (network error), or a gateway answered 502,
 *   503 or 504 for the server.
 * - `timed_out`: the server kept answering 425 `playback_preparing` past the readiness deadline.
 * - `unavailable`: any other refusal, such as no playable rendition.
 */
export type PlaybackFailureKind =
  'conversion_failed' | 'session_failed' | 'no_response' | 'timed_out' | 'unavailable';

export class PlaybackPreparationError extends Error {
  readonly kind: PlaybackFailureKind;

  constructor(kind: PlaybackFailureKind, options?: { cause?: unknown }) {
    // The message predates the kinds; callers that log or match it keep working.
    super('playback_unavailable', options);
    this.name = 'PlaybackPreparationError';
    this.kind = kind;
  }
}

const GATEWAY_STATUSES = new Set([502, 503, 504]);

/** The failure kind of an error thrown while a playback session was prepared. */
export function playbackFailureKind(error: unknown): PlaybackFailureKind {
  if (error instanceof PlaybackPreparationError) return error.kind;
  if (error instanceof VelvetSdkError) {
    return error.status !== undefined && GATEWAY_STATUSES.has(error.status)
      ? 'no_response'
      : 'unavailable';
  }
  // callVelvetSdk wraps a fetch TypeError (no answer at all) with it as the cause.
  if (error instanceof Error && error.cause instanceof TypeError) return 'no_response';
  return 'unavailable';
}
