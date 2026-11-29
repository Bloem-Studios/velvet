import type {
  DiagnosticErrorInput,
  DiagnosticEventFields,
  DiagnosticEventName,
} from './diagnosticsLog';

/**
 * Where app code reports what a problem report may carry, without loading the rings:
 * the SDK transport, the playback session manager and the player call these, and they do nothing
 * until the diagnostics rings (diagnosticsLog.ts, loaded with the app shell) register themselves.
 * Keeping this module tiny keeps the rings out of every chunk that reports. Everything reported is
 * typed (codes, ids, states, counts); there is no message to pass.
 */

export type { DiagnosticErrorInput } from './diagnosticsLog';

export interface PlaybackSessionInput {
  sessionId: string;
  sceneId: string;
  renditionId?: string;
  intent?: string;
  epoch?: number;
}

export interface PlaybackStateInput {
  sessionId?: string;
  sceneId?: string;
  renditionId?: string;
  positionMs?: number;
  playerState?: string;
  /** A code (a playback failure reason), never text. */
  lastError?: string;
  epoch?: number;
}

export interface DiagnosticsSink {
  recordDiagnosticError(error: DiagnosticErrorInput): void;
  notePlaybackSession(session: PlaybackSessionInput): void;
  notePlaybackState(state: PlaybackStateInput): void;
  logDiagnosticEvent<E extends DiagnosticEventName>(
    event: E,
    fields: DiagnosticEventFields[E],
    epoch?: number
  ): void;
}

let sink: DiagnosticsSink | null = null;

export function setDiagnosticsSink(next: DiagnosticsSink | null): void {
  sink = next;
}

export const reportDiagnosticError = (error: DiagnosticErrorInput): void =>
  sink?.recordDiagnosticError(error);

export const reportPlaybackSession = (session: PlaybackSessionInput): void =>
  sink?.notePlaybackSession(session);

export const reportPlaybackState = (state: PlaybackStateInput): void =>
  sink?.notePlaybackState(state);

export const reportDiagnosticEvent = <E extends DiagnosticEventName>(
  event: E,
  fields: DiagnosticEventFields[E],
  epoch?: number
): void => sink?.logDiagnosticEvent(event, fields, epoch);
