// Bloem: Silo's error answers for the client routes: RFC 9457 problem+json with the four members Silo's apps
// decode strictly (type, title, status, detail). Android takes the code from the last segment of `type`; Apple
// needs every member. Never Go's plain "404 page not found" text, which makes the apps call the server too old
// (docs/bloem/silo-client-api-survey.md). The admin routes keep {"error": code} (authRoutes.sendError).

const TYPE_BASE = 'https://siloserver.org/problems/';

const TITLES = Object.freeze({
  400: 'Bad Request',
  401: 'Unauthorized',
  403: 'Forbidden',
  404: 'Not Found',
  409: 'Conflict',
  410: 'Gone',
  413: 'Content Too Large',
  416: 'Range Not Satisfiable',
  422: 'Unprocessable Content',
  429: 'Too Many Requests',
  500: 'Internal Server Error',
  501: 'Not Implemented',
  502: 'Bad Gateway',
  503: 'Service Unavailable',
});

/** The problem document for a status and code (`not_found`, `unauthenticated`, ...). */
export function problemBody(status, code, detail) {
  const title = TITLES[status] ?? 'Error';
  return { type: `${TYPE_BASE}${code}`, title, status, detail: detail || title, code };
}

/** Sends a problem+json answer. */
export function sendProblem(res, status, code, detail) {
  res.status(status).type('application/problem+json');
  res.set('Cache-Control', 'no-store');
  return res.send(JSON.stringify(problemBody(status, code, detail)));
}
