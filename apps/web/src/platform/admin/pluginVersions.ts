// SemVer precedence, including prereleases; source indexes are validated by Core.
export const comparePluginVersions = (a: string, b: string): number => {
  const parse = (value: string) => {
    const version = value.replace(/^v/, '').split('+')[0];
    const separator = version.indexOf('-');
    const release = separator < 0 ? version : version.slice(0, separator);
    const pre = separator < 0 ? undefined : version.slice(separator + 1);
    return { release: release.split('.').map(Number), pre: pre?.split('.') };
  };
  const left = parse(a),
    right = parse(b);
  for (let i = 0; i < 3; i++) {
    const difference = (left.release[i] || 0) - (right.release[i] || 0);
    if (difference) return difference;
  }
  if (!left.pre || !right.pre) return left.pre ? -1 : right.pre ? 1 : 0;
  for (let i = 0; i < Math.max(left.pre.length, right.pre.length); i++) {
    const l = left.pre[i],
      r = right.pre[i];
    if (l === r) continue;
    if (l === undefined) return -1;
    if (r === undefined) return 1;
    const ln = /^\d+$/.test(l),
      rn = /^\d+$/.test(r);
    if (ln && rn) return Number(l) - Number(r);
    if (ln !== rn) return ln ? -1 : 1;
    return l < r ? -1 : 1;
  }
  return 0;
};
