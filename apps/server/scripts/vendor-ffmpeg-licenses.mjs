#!/usr/bin/env node
// Vendors the licence texts and copyright notices of the packaged FFmpeg and of everything its
// build puts in the binary (internal/buildinfo/ffmpeg.lock.json) into media/licenses/<library>/,
// each read at the exact revision the lock pins. It writes
// media/ffmpeg-licenses.lock.json (every file's path, revision and SHA-256) and
// media/licenses/SHA256SUMS, which the image build verifies before installing the texts at
// /usr/share/licenses/velvet-server/ffmpeg/.
//
// What ships: every lock entry whose code is linked or compiled in from headers (`use` linked or
// headers), including the sub-dependencies the recipes fetch themselves and the Rust crates rav1e
// and librsvg link (scripts/ffmpeg-rust-crates.sh lists those). Build-only and unlinked entries
// ship nothing and are recorded as such. For a git source: its top-level licence files, a REUSE
// LICENSES/ directory, and the licence files of code vendored inside it (third_party/ and the
// like), at their original paths, with symlinks resolved to the text they point at. For a crate:
// the licence files of the .crate file whose SHA-256 the lock records.
//
// Run it by hand whenever the lock changes; CI and the image build never fetch:
//   node scripts/vendor-ffmpeg-licenses.mjs            # rewrite media/licenses
//   node scripts/vendor-ffmpeg-licenses.mjs --check    # refetch and compare, change nothing
//
// It exits non-zero if a pinned revision or crate cannot be fetched or verified, or if any shipped
// entry has no licence text at its pinned revision. Commands run through execFile with argument
// arrays, never a shell.

import { execFile } from 'node:child_process';
import { createHash } from 'node:crypto';
import { mkdir, mkdtemp, readFile, rm, writeFile } from 'node:fs/promises';
import { tmpdir } from 'node:os';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import { promisify } from 'node:util';
import { gunzipSync } from 'node:zlib';

const run = promisify(execFile);
const root = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..');
const lockPath = path.join(root, 'internal/buildinfo/ffmpeg.lock.json');
const outputDir = path.join(root, 'media/licenses');
const manifestPath = path.join(root, 'media/ffmpeg-licenses.lock.json');
const check = process.argv.includes('--check');

// Licence and notice files by name: COPYING, COPYING.LGPLv2.1, LICENSE, LICENSE.md, LICENCE,
// LICENSE-MIT, NOTICE, COPYRIGHT, PATENTS (AOM's patent licence), UNLICENSE, and REUSE LICENSES/.
const LICENCE_FILE = /^(copying|licen[cs]e|notice|copyright|patents|unlicense)([._-][^/]*)?$/i;
const LICENCE_DIR = /^licenses$/i;
const AUTHORS_FILE = /^(authors|contributors|credits)([._-][^/]*)?$/i;
// Code vendored inside a source tree, whose own licence files ship with it.
const VENDORED_DIR = /^(third_party|third-party|thirdparty|3rdparty|extern|external|deps|vendor|contrib|subprojects)$/i;
const SHIPPED_USES = new Set(['linked', 'headers']);

// Entries with no licence file at their pinned revision: their terms are in a README or in the
// header comment of the files the build uses, so that text ships (marked as an excerpt).
const NOTICE_SOURCES = {
  libglvnd: [{ path: 'README.md' }],
  'AviSynth+ headers (library opened only if present)': [
    { path: 'avs_core/include/avisynth_c.h', leadingComment: true },
  ],
  'nv-codec-headers (runtime from the host driver)': [
    { path: 'include/ffnvcodec/nvEncodeAPI.h', leadingComment: true },
  ],
};

// Crates whose .crate has no licence file and records no source commit: where their notice is.
const CRATE_NOTICE_SOURCES = {
  // The release commit that set av_metrics/Cargo.toml to 0.9.1 (no v0.9.1 tag exists).
  'av-metrics 0.9.1': {
    repository: 'https://github.com/rust-av/av-metrics.git',
    commit: '1d43898f3e3cc843dd7a8898370f16e6fb5f9546',
    files: ['LICENSE'],
  },
  // MPL-2.0: its source files carry the licence notice; stylo has no licence file for it.
  'selectors 0.40.0': { crateFile: 'lib.rs', leadingComment: true },
};

const sha256 = (data) => createHash('sha256').update(data).digest('hex');

// The comment block a source file opens with (// lines or one /* */ block).
const leadingComment = (text) => {
  const lines = text.split('\n');
  if (lines[0].trimStart().startsWith('/*')) {
    const end = lines.findIndex((line) => line.includes('*/'));
    return `${lines.slice(0, end + 1).join('\n')}\n`;
  }
  const end = lines.findIndex((line) => line.trim() !== '' && !line.trimStart().startsWith('//'));
  return `${lines.slice(0, end === -1 ? lines.length : end).join('\n').trimEnd()}\n`;
};

const git = async (cwd, ...args) =>
  (await run('git', args, { cwd, maxBuffer: 256 << 20, encoding: 'buffer' })).stdout;

const retry = async (what, action) => {
  let lastError;
  // Upstream hosts fail transiently (502s from Savannah, for one): three rounds, backing off.
  for (let round = 0; round < 3; round += 1) {
    try {
      return await action();
    } catch (error) {
      lastError = error;
      await new Promise((resolve) => setTimeout(resolve, 2000 * (round + 1)));
    }
  }
  throw new Error(`${what}: ${lastError?.stderr?.toString() || lastError}`);
};

// Fetches revision (a commit or a tag) without blobs and returns the commit it names.
const fetchRevision = async (work, repository, revision) => {
  await git(work, 'init', '-q');
  const ref = /^[0-9a-f]{40}$/.test(revision) ? revision : `refs/tags/${revision}`;
  return retry(`fetch ${repository} ${revision}`, async () => {
    try {
      await git(work, 'fetch', '-q', '--depth', '1', '--filter=blob:none', repository, ref);
    } catch {
      await git(work, 'fetch', '-q', '--depth', '1', repository, ref);
    }
    return (await git(work, 'rev-parse', 'FETCH_HEAD^{commit}')).toString().trim();
  });
};

// FFmpeg's lock pins a short commit; resolve it on its release branch.
const fetchShortCommit = async (work, repository, branch, short) => {
  await git(work, 'init', '-q');
  await retry(`fetch ${repository} ${branch}`, () =>
    git(work, 'fetch', '-q', '--filter=blob:none', '--depth', '400', repository, `refs/heads/${branch}`)
  );
  return (await git(work, 'rev-parse', `${short}^{commit}`)).toString().trim();
};

// A file's content at commit, following symlinks (a REUSE pointer such as LICENSES/ISC.txt ->
// ../COPYING) to the text they name.
const readFollowing = async (work, commit, file, modes) => {
  let current = file;
  for (let hops = 0; hops < 8; hops += 1) {
    const data = await git(work, 'show', `${commit}:${current}`);
    if (modes.get(current) !== '120000') return data;
    current = path.posix.normalize(path.posix.join(path.posix.dirname(current), data.toString('utf8').trim()));
    if (current.startsWith('..')) throw new Error(`${file} points outside the tree`);
  }
  throw new Error(`${file}: too many symlinks`);
};

const licenceFilesIn = async (work, commit, name) => {
  const listing = (await git(work, 'ls-tree', '-r', commit)).toString().split('\n').filter(Boolean);
  const modes = new Map();
  for (const line of listing) {
    const [meta, file] = line.split('\t');
    modes.set(file, meta.split(' ')[0]);
  }
  const tree = [...modes.keys()].filter((file) => modes.get(file) !== '160000');
  const topLevel = tree.filter((file) => !file.includes('/'));
  let chosen = topLevel.filter((file) => LICENCE_FILE.test(file));
  chosen.push(...tree.filter((file) => LICENCE_DIR.test(file.split('/')[0]) && file.split('/').length === 2));
  if (chosen.length === 0 && !NOTICE_SOURCES[name]) {
    // Nothing at the top: the shallowest licence files elsewhere (e.g. doc/COPYING).
    const nested = tree.filter((file) => LICENCE_FILE.test(path.posix.basename(file)) && file.split('/').length <= 3);
    const depth = Math.min(...nested.map((file) => file.split('/').length));
    chosen = nested.filter((file) => file.split('/').length === depth);
  }
  const files = [];
  if (chosen.length === 0 && NOTICE_SOURCES[name]) {
    for (const source of NOTICE_SOURCES[name]) {
      const data = await readFollowing(work, commit, source.path, modes);
      files.push({
        path: source.leadingComment ? `${source.path}.notice` : source.path,
        excerpt: Boolean(source.leadingComment),
        data: source.leadingComment ? Buffer.from(leadingComment(data.toString('utf8'))) : data,
      });
    }
  } else {
    // Code vendored inside the tree: <dir>/<component>/<licence file>, one level deeper at most.
    chosen.push(
      ...tree.filter((file) => {
        const parts = file.split('/');
        const at = parts.findIndex((part) => VENDORED_DIR.test(part));
        return at !== -1 && parts.length - at >= 3 && parts.length - at <= 4 && LICENCE_FILE.test(parts.at(-1));
      })
    );
    for (const file of [...new Set(chosen)].sort()) {
      files.push({ path: file, data: await readFollowing(work, commit, file, modes) });
    }
  }
  // AUTHORS goes with the licence when the licence relies on it for its copyright holders.
  if (files.some(({ data }) => /\bAUTHORS\b/.test(data.toString('utf8')))) {
    for (const file of topLevel.filter((entry) => AUTHORS_FILE.test(entry))) {
      files.push({ path: file, data: await readFollowing(work, commit, file, modes) });
    }
  }
  return files;
};

// Subversion over HTTP: a file at a revision through the WebDAV baseline-collection path.
const svnFiles = async (repository, revision) => {
  const url = new URL(repository);
  const segments = url.pathname.split('/').filter(Boolean);
  const trunk = segments.indexOf('trunk');
  const rootPath = segments.slice(0, trunk).join('/');
  const rest = segments.slice(trunk).join('/');
  // svn.xvid.org serves anonymous reads to the user "anonymous" with an empty password.
  const headers =
    url.hostname === 'svn.xvid.org' ? { Authorization: `Basic ${Buffer.from('anonymous:').toString('base64')}` } : {};
  const files = [];
  for (const name of ['COPYING', 'LICENSE', 'LICENCE', 'COPYRIGHT', 'NOTICE', 'AUTHORS']) {
    const fileUrl = `${url.origin}/${rootPath ? `${rootPath}/` : ''}!svn/bc/${revision}/${rest}/${name}`;
    const response = await retry(`fetch ${fileUrl}`, async () => {
      const answer = await fetch(fileUrl, { headers });
      if (answer.status !== 404 && !answer.ok) throw new Error(`HTTP ${answer.status}`);
      return answer;
    });
    if (response.status === 404) continue;
    files.push({ path: name, data: Buffer.from(await response.arrayBuffer()) });
  }
  if (files.length && !files.some(({ data }) => /\bAUTHORS\b/.test(data.toString('utf8')))) {
    return files.filter((file) => file.path !== 'AUTHORS');
  }
  return files;
};

// Entries of a (gzip-decompressed) tar archive: ustar names with prefix, pax path overrides and GNU
// long names. Returns { name, type, data }.
const untar = (archive) => {
  const entries = [];
  let offset = 0;
  let longName = null;
  let paxPath = null;
  const text = (start, length) => archive.subarray(start, start + length).toString('utf8').replace(/\0.*$/s, '');
  while (offset + 512 <= archive.length) {
    const header = archive.subarray(offset, offset + 512);
    if (header.every((byte) => byte === 0)) break;
    const size = Number.parseInt(text(offset + 124, 12).trim() || '0', 8);
    const type = String.fromCharCode(header[156] || 48);
    const prefix = text(offset + 345, 155);
    let name = text(offset, 100);
    if (prefix) name = `${prefix}/${name}`;
    const data = archive.subarray(offset + 512, offset + 512 + size);
    offset += 512 + Math.ceil(size / 512) * 512;
    if (type === 'L') {
      longName = data.toString('utf8').replace(/\0.*$/s, '');
      continue;
    }
    if (type === 'x') {
      const match = /(?:^|\n)\d+ path=([^\n]*)\n/.exec(data.toString('utf8'));
      if (match) paxPath = match[1];
      continue;
    }
    if (type === 'g') continue;
    entries.push({ name: paxPath ?? longName ?? name, type, data });
    longName = null;
    paxPath = null;
  }
  return entries;
};

// A crate's licence files, from the .crate file the lock pins by SHA-256.
const crateFiles = async (library) => {
  const crate = library.repository.split('/').pop();
  const url = `https://static.crates.io/crates/${crate}/${crate}-${library.revision}.crate`;
  const archive = await retry(`fetch ${url}`, async () => {
    const response = await fetch(url);
    if (!response.ok) throw new Error(`HTTP ${response.status}`);
    return Buffer.from(await response.arrayBuffer());
  });
  if (sha256(archive) !== library.checksum) {
    throw new Error(`${crate} ${library.revision}: .crate SHA-256 differs from the lock`);
  }
  const prefix = `${crate}-${library.revision}/`;
  const entries = untar(gunzipSync(archive)).filter((entry) => entry.name.startsWith(prefix) && entry.type !== '2');
  const byPath = new Map(entries.map((entry) => [entry.name.slice(prefix.length), entry.data]));
  const top = [...byPath.keys()].filter((file) => !file.includes('/'));
  const chosen = [
    ...top.filter((file) => LICENCE_FILE.test(file)),
    ...[...byPath.keys()].filter((file) => LICENCE_DIR.test(file.split('/')[0]) && file.split('/').length === 2),
  ].sort();
  const files = chosen.map((file) => ({ path: file, data: byPath.get(file) }));
  if (files.some(({ data }) => /\bAUTHORS\b/.test(data.toString('utf8')))) {
    for (const file of top.filter((entry) => AUTHORS_FILE.test(entry))) files.push({ path: file, data: byPath.get(file) });
  }
  const override = CRATE_NOTICE_SOURCES[`${crate} ${library.revision}`];
  if (files.length === 0 && override?.crateFile) {
    const data = byPath.get(override.crateFile);
    if (data) {
      files.push({
        path: `${override.crateFile}.notice`,
        excerpt: true,
        data: override.leadingComment ? Buffer.from(leadingComment(data.toString('utf8'))) : data,
      });
    }
    return { commit: null, files, noticeFromSource: true };
  }
  if (files.length === 0 && override?.repository) {
    const work = await mkdtemp(path.join(tmpdir(), 'velvet-licence-'));
    try {
      const commit = await fetchRevision(work, override.repository, override.commit);
      for (const file of override.files) files.push({ path: file, data: await git(work, 'show', `${commit}:${file}`) });
      return { commit: null, files, source: `${override.repository}@${commit}` };
    } finally {
      await rm(work, { recursive: true, force: true });
    }
  }
  if (files.length === 0) {
    // A .crate without licence files records the commit it was packaged from: read the licence
    // files of its repository at that commit (beside the crate's path, else at the root).
    const vcs = byPath.get('.cargo_vcs_info.json');
    const manifest = byPath.get('Cargo.toml')?.toString('utf8') ?? '';
    const repository = /^repository\s*=\s*"([^"]+)"/m.exec(manifest)?.[1];
    const info = vcs ? JSON.parse(vcs.toString('utf8')) : null;
    if (repository && info?.git?.sha1) {
      const work = await mkdtemp(path.join(tmpdir(), 'velvet-licence-'));
      try {
        const commit = await fetchRevision(work, repository.replace(/\/+$/, ''), info.git.sha1);
        const listing = (await git(work, 'ls-tree', '-r', '--name-only', commit)).toString().split('\n').filter(Boolean);
        const inVcs = info.path_in_vcs ? `${info.path_in_vcs.replace(/\/+$/, '')}/` : '';
        const candidates = (dir) => listing.filter((file) => file.startsWith(dir) && !file.slice(dir.length).includes('/') && LICENCE_FILE.test(file.slice(dir.length)));
        const found = candidates(inVcs).length ? candidates(inVcs) : candidates('');
        for (const file of found.sort()) {
          files.push({ path: path.posix.basename(file), data: await git(work, 'show', `${commit}:${file}`) });
        }
        return { commit: null, files, source: `${repository}@${commit}` };
      } finally {
        await rm(work, { recursive: true, force: true });
      }
    }
  }
  return { commit: null, files };
};

const collect = async (library) => {
  if (library.checksum) return crateFiles(library);
  if (library.repository.includes('svn.')) {
    return { commit: null, files: await svnFiles(library.repository, library.revision) };
  }
  const work = await mkdtemp(path.join(tmpdir(), 'velvet-licence-'));
  try {
    const commit = library.branch
      ? await fetchShortCommit(work, library.repository, library.branch, library.revision)
      : await fetchRevision(work, library.repository, library.revision);
    return { commit, files: await licenceFilesIn(work, commit, library.name) };
  } finally {
    await rm(work, { recursive: true, force: true });
  }
};

const mapLimited = async (items, limit, worker) => {
  const results = new Array(items.length);
  let next = 0;
  await Promise.all(
    Array.from({ length: limit }, async () => {
      while (next < items.length) {
        const index = next++;
        results[index] = await worker(items[index], index);
      }
    })
  );
  return results;
};

const safe = (text) => text.replace(/[^A-Za-z0-9._+-]/g, '-');
const slugify = (name) => name.toLowerCase().replace(/[^a-z0-9]+/g, '-').replace(/^-|-$/g, '');
// A crate's directory is <crate>-<version>; a git source's is its repository's name.
const slugFor = (library) =>
  library.checksum
    ? safe(`${library.repository.split('/').pop()}-${library.revision}`)
    : safe(library.repository.replace(/\/+$/, '').split('/').pop().replace(/\.git$/, ''));

const lock = JSON.parse(await readFile(lockPath, 'utf8'));
const all = [
  {
    name: 'FFmpeg',
    // Fetched from FFmpeg's GitHub mirror (the same history), which serves partial clones.
    repository: 'https://github.com/FFmpeg/FFmpeg.git',
    lockRepository: lock.upstream.repository,
    revision: lock.upstream.commit,
    branch: lock.upstream.branch,
    use: 'linked',
  },
  ...lock.libraries.map((library) => ({ ...library, lockRepository: library.repository, branch: undefined })),
];
const shipped = all.filter((library) => SHIPPED_USES.has(library.use ?? 'linked'));
const notShipped = all
  .filter((library) => !SHIPPED_USES.has(library.use ?? 'linked'))
  .map((library) => ({ name: library.name, use: library.use }));
const slugs = new Map();
for (const library of shipped) {
  let slug = library.name === 'FFmpeg' ? 'FFmpeg' : slugFor(library);
  if (slugs.has(slug)) slug = `${slug}-${slugify(library.name)}`;
  if (slugs.has(slug)) throw new Error(`duplicate licence directory ${slug}`);
  slugs.set(slug, library.name);
  library.directory = slug;
}

const collected = await mapLimited(shipped, 8, async (library) => {
  const result = await collect(library);
  process.stderr.write(`${result.files.length ? 'ok     ' : 'MISSING'} ${library.name} @ ${library.revision}\n`);
  return { library, ...result };
});

const manifest = {
  description:
    'Licence texts and copyright notices of the packaged FFmpeg and of every ffmpeg.lock.json entry whose code is in the binary, each read at the revision (or, for a Rust crate, the .crate SHA-256) the lock pins. Written by scripts/vendor-ffmpeg-licenses.mjs; installed at /usr/share/licenses/velvet-server/ffmpeg/<directory>/<path>.',
  libraries: [],
  // Build-only and unlinked entries: nothing of them is in the binary, so nothing ships.
  notShipped,
  // No licence file at the pinned revision; the README or header notice ships instead.
  noLicenceFile: [],
  missing: [],
};
const sums = [];
const writes = [];
for (const { library, commit, files, source, noticeFromSource } of collected) {
  const entry = {
    name: library.name,
    repository: library.lockRepository,
    revision: library.revision,
    ...(library.checksum ? { checksum: library.checksum } : {}),
    ...(commit ? { commit } : {}),
    ...(source ? { licenceSource: source } : {}),
    directory: library.directory,
    files: files.map((file) => ({
      path: file.path,
      sha256: sha256(file.data),
      ...(file.excerpt ? { excerpt: 'leading comment' } : {}),
    })),
  };
  manifest.libraries.push(entry);
  if (files.length === 0) manifest.missing.push(library.name);
  if ((NOTICE_SOURCES[library.name] || noticeFromSource) && files.length) manifest.noLicenceFile.push(library.name);
  for (const [index, file] of files.entries()) {
    sums.push(`${entry.files[index].sha256}  ${library.directory}/${file.path}`);
    writes.push({ target: path.join(outputDir, library.directory, file.path), data: file.data });
  }
}
sums.sort((left, right) => left.slice(66).localeCompare(right.slice(66)));
const manifestText = `${JSON.stringify(manifest, null, 2)}\n`;
const sumsText = `${sums.join('\n')}\n`;

if (check) {
  const current = await readFile(manifestPath, 'utf8').catch(() => '');
  if (current !== manifestText) {
    process.stderr.write('media/ffmpeg-licenses.lock.json differs from the pinned revisions\n');
    process.exitCode = 1;
  } else {
    process.stderr.write('vendored licence texts match the pinned revisions\n');
  }
} else {
  await rm(outputDir, { recursive: true, force: true });
  for (const { target, data } of writes) {
    await mkdir(path.dirname(target), { recursive: true });
    await writeFile(target, data);
  }
  await writeFile(path.join(outputDir, 'SHA256SUMS'), sumsText);
  await writeFile(manifestPath, manifestText);
}
if (manifest.noLicenceFile.length) {
  process.stderr.write(`no licence file, notice from README or header: ${manifest.noLicenceFile.join(', ')}\n`);
}
if (manifest.missing.length) {
  process.stderr.write(`no licence text at the pinned revision: ${manifest.missing.join(', ')}\n`);
  process.exitCode = 1;
}
