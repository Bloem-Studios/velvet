// Express 4 mount paths matched `/prefix/` as well as `/prefix`, so they consumed one extra slash:
// `/jellyfin//web/` reached the `/web` route. Express 5 leaves `//web/`, which no route matches.
// Protocol routers start with this middleware to keep the Express 4 behaviour. It only removes a
// single leading slash of the path relative to the mount (never `.` or encoded segments), and only
// when the router is mounted, so a router called at the root keeps `//` as an unmatched path.
export const consumeMountSlash = (req, _res, next) => {
  if (req.baseUrl && req.url.startsWith('//')) req.url = req.url.slice(1);
  next();
};
