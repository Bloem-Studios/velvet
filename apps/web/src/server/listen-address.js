// Web's listen address from HOST. An IPv6 address may be written in URL brackets ([::],
// [fd00::5]); Node's listen() wants the bare address and fails with ENOTFOUND on the
// bracketed form, so one pair of brackets is removed. Empty means all interfaces.

/** The address to pass to listen() for a HOST value. */
export const listenHost = (raw) => {
  const host = String(raw ?? '').trim();
  if (host === '') return '0.0.0.0';
  return host.replace(/^\[(.*)\]$/, '$1');
};
