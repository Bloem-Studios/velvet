// The error every Velvet SDK call rejects with. Its own module, so code that only recognises it
// (the query client's retry rule, loaded with the entry) does not load the SDK's transport.
export class VelvetSdkError extends Error {
  readonly code?: string;
  readonly status?: number;
  readonly method?: string;
  readonly retryAfterMs?: number;
  readonly details?: Readonly<Record<string, unknown>>;

  constructor(
    message: string,
    code?: string,
    http?: {
      status: number;
      method: string;
      retryAfterMs?: number;
    },
    details?: Readonly<Record<string, unknown>>
  ) {
    super(message);
    this.name = 'VelvetSdkError';
    this.code = code;
    this.status = http?.status;
    this.method = http?.method;
    this.retryAfterMs = http?.retryAfterMs;
    this.details = details;
  }
}
