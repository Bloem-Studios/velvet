// Express 5 defaults to the "simple" query parser (node:querystring), which keeps `a[]=1` and
// `a[0]=1` as literal keys. Protocol clients may send bracketed arrays (`actorsIds[]=12`), so the
// gateway keeps Express 4's qs-based "extended" parser. Routers mounted on the app read
// `req.query` through the app's setting, so this covers every protocol router.
export const configureGatewayQueryParsing = (app) => {
  app.set('query parser', 'extended');
  return app;
};
