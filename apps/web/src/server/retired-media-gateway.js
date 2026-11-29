// The former Stash-shaped media gateway is intentionally absent. Opaque Velvet media resources
// are served only under /api/v1 and unknown legacy paths fail closed. `{*splat}` keeps Express 4's
// `/media/*`, which also matched `/media/` itself; `/media` without a slash is left to later routes.
export const mountRetiredMediaGateway = (app) =>
  app.all('/media/{*splat}', (_req, res) =>
    res.status(404).json({ error: 'Not found', message: 'Legacy media routes are retired.' })
  );
