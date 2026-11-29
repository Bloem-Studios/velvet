import { pathToFileURL } from "node:url";
import { randomUUID } from "node:crypto";

export function createSmokeClient({
  base,
  readonly = true,
  timeoutMs = 10000,
  maxBytes = 1048576,
  cookie = "",
}) {
  const origin = new URL(base);
  if (
    !["http:", "https:"].includes(origin.protocol) ||
    origin.username ||
    origin.password
  )
    throw new Error("Invalid smoke origin");
  if (!Number.isFinite(timeoutMs) || timeoutMs <= 0 || timeoutMs > 60000)
    throw new Error("Invalid request timeout");
  return {
    base: origin,
    async request(
      path,
      options = {},
      expected = [200],
      kind = "json",
      budget = maxBytes,
    ) {
      const url = new URL(path, origin);
      if (url.origin !== origin.origin || url.username || url.password)
        throw new Error("Smoke requests must use the same origin");
      const method = options.method || "GET";
      if (readonly && !["GET", "HEAD"].includes(method))
        throw new Error("Production smoke is read-only");
      const controller = new AbortController();
      const timer = setTimeout(() => controller.abort(), timeoutMs);
      try {
        const response = await fetch(url, {
          ...options,
          redirect: "manual",
          signal: controller.signal,
          headers: {
            Accept: kind === "json" ? "application/json" : "*/*",
            ...(cookie ? { Cookie: cookie } : {}),
            ...(options.body ? { "Content-Type": "application/json" } : {}),
            ...(options.headers || {}),
          },
        });
        if (!expected.includes(response.status))
          throw new Error(`Smoke request failed: HTTP ${response.status}`);
        const declared = Number(response.headers.get("content-length"));
        if (Number.isFinite(declared) && declared > budget)
          throw new Error("Response exceeds smoke byte limit");
        const chunks = [];
        let size = 0;
        for await (const chunk of response.body || []) {
          size += chunk.length;
          if (size > budget)
            throw new Error("Response exceeds smoke byte limit");
          chunks.push(chunk);
        }
        const bytes = Buffer.concat(chunks);
        const type = response.headers.get("content-type") || "";
        if (kind === "bytes")
          return {
            bytes,
            type,
            headers: response.headers,
            status: response.status,
          };
        if (kind === "text") return bytes.toString("utf8");
        if (!type.includes("application/json"))
          throw new Error("Expected a JSON response");
        try {
          return JSON.parse(bytes.toString("utf8"));
        } catch {
          throw new Error("Invalid JSON response");
        }
      } catch (error) {
        if (controller.signal.aborted)
          throw new Error("Smoke request timed out");
        throw error;
      } finally {
        clearTimeout(timer);
        controller.abort();
      }
    },
  };
}

function id(value) {
  if (typeof value !== "string" || !/^[a-zA-Z0-9-]{1,80}$/.test(value))
    throw new Error("Missing or invalid fixture/catalog ID");
  return encodeURIComponent(value);
}

function renditionOf(scene) {
  return scene.editions
    ?.flatMap((edition) => edition.presentations || [])
    .flatMap((presentation) => presentation.renditions || [])[0];
}

async function verifyArtwork(client, url) {
  if (!url) throw new Error("Existing scene has no ready artwork");
  const { bytes, type } = await client.request(
    url,
    {},
    [200],
    "bytes",
    4 * 1024 * 1024,
  );
  const jpeg = bytes[0] === 255 && bytes[1] === 216 && bytes[2] === 255;
  const png = bytes
    .subarray(0, 8)
    .equals(Buffer.from([137, 80, 78, 71, 13, 10, 26, 10]));
  const webp =
    bytes.toString("ascii", 0, 4) === "RIFF" &&
    bytes.toString("ascii", 8, 12) === "WEBP";
  if (
    !(
      (type.startsWith("image/jpeg") && jpeg) ||
      (type.startsWith("image/png") && png) ||
      (type.startsWith("image/webp") && webp)
    )
  ) {
    throw new Error("Artwork content type or signature is invalid");
  }
}

export async function verifyExistingScene(client, sceneID, expectedLibraryID) {
  await client.request("/healthz");
  const scene = await client.request(`/api/v1/scenes/${id(sceneID)}`);
  if (expectedLibraryID && scene.library?.id !== expectedLibraryID)
    throw new Error("Scene belongs to a different library");
  await verifyArtwork(client, scene.artworkUrl);
  const rendition = renditionOf(scene);
  const media = await client.request(
    `/api/v1/scenes/${id(sceneID)}/renditions/${id(rendition?.id)}/original`,
    { headers: { Range: "bytes=0-65535" } },
    [206],
    "bytes",
    65536,
  );
  const range = /^bytes 0-(\d+)\/(\d+)$/.exec(
    media.headers.get("content-range") || "",
  );
  if (
    !range ||
    Number(range[1]) + 1 !== media.bytes.length ||
    Number(range[2]) < media.bytes.length ||
    media.bytes.length === 0 ||
    !/^(video\/|application\/octet-stream)/.test(media.type)
  ) {
    throw new Error("Original-media range delivery is invalid");
  }
  return {
    libraryId: scene.library?.id,
    sceneId: sceneID,
    artwork: "verified",
    originalRange: "verified",
    mode: "read-only",
  };
}

export async function waitForAutomaticArtwork(client, libraryID, sceneID, timeoutMs) {
  const deadline = Date.now() + timeoutMs;
  while (Date.now() < deadline) {
    const artwork = await client.request(`/api/v1/libraries/${id(libraryID)}/artwork/scene/${id(sceneID)}/cover`);
    if (artwork.status === "ready" && artwork.assetId && artwork.url) return artwork;
    // Failed is not terminal while automatic retries remain. The deadline also
    // bounds exhausted failures without introducing a manual generation call.
    await new Promise((resolve) => setTimeout(resolve, 500));
  }
  throw new Error("Automatic artwork generation timed out");
}

const assetSnapshot = (items) => items.map(({ id, type, jobId, status, attemptCount, checksum }) =>
  ({ id, type, jobId, status, attemptCount, checksum })).sort((a, b) => a.id.localeCompare(b.id));
const fileSnapshot = (items) => items.map(({ id, blobId, inspection }) =>
  ({ id, blobId, status: inspection.status, attemptCount: inspection.attemptCount })).sort((a, b) => a.id.localeCompare(b.id));

export async function verifyFixtureRescan(client, previous, timeoutMs, settleMs = 6000) {
  if (previous?.mode !== "isolated-fixture" || !previous.assets?.length || !previous.files?.length)
    throw new Error("A completed disposable fixture proof is required");
  const base = `/api/v1/libraries/${id(previous.libraryId)}`;
  const library = await client.request(base);
  if (!library.name?.startsWith("Smoke fixture ")) throw new Error("Refusing to rescan a non-fixture library");
  const assertStable = async () => {
    const assets = await client.request(`${base}/generated-assets?limit=100`);
    const files = await client.request(`${base}/files?limit=200`);
    if (files.nextCursor || JSON.stringify(assetSnapshot(assets.items)) !== JSON.stringify(assetSnapshot(previous.assets)) ||
      JSON.stringify(fileSnapshot(files.items)) !== JSON.stringify(previous.files))
      throw new Error("Restart/rescan created duplicate work or changed asset/inspection identity");
  };
  await assertStable();
  const scan = await client.request(`${base}/scans`, { method: "POST", body: "{}" }, [202]);
  const deadline = Date.now() + timeoutMs;
  let completed = false;
  while (Date.now() < deadline) {
    const result = await client.request(`${base}/scans/${id(scan.id)}`);
    if (result.status === "completed") {
      if (result.newFiles !== 0 || result.changedFiles !== 0 || result.hashedFiles !== 0 ||
        result.bytesHashed !== 0 || result.missingFiles !== 0 || result.failedFiles !== 0 ||
        result.unchangedFiles !== previous.files.length || result.observedFiles !== previous.files.length)
        throw new Error("Unchanged fixture rescan repeated inventory work");
      completed = true;
      break;
    }
    if (["failed", "cancelled"].includes(result.status)) throw new Error("Fixture rescan failed");
    await new Promise((resolve) => setTimeout(resolve, 500));
  }
  if (!completed) throw new Error("Fixture rescan timed out");
  const settleUntil = Date.now() + settleMs;
  do {
    await assertStable();
    if (Date.now() >= settleUntil) break;
    await new Promise((resolve) => setTimeout(resolve, 500));
  } while (true);
  return { ...previous, unchangedRescan: "verified", restart: "verified" };
}

async function runFixture(client, timeoutMs) {
  const deadline = Date.now() + timeoutMs;
  const poll = async (path, predicate) => {
    while (Date.now() < deadline) {
      const value = await client.request(path);
      if (predicate(value)) return value;
      if (["failed", "cancelled"].includes(value.status))
        throw new Error("Fixture background operation failed");
      await new Promise((resolve) => setTimeout(resolve, 500));
    }
    throw new Error("Fixture operation timed out");
  };
  const post = (path, value, expected = [201]) =>
    client.request(
      path,
      { method: "POST", body: JSON.stringify(value) },
      expected,
    );
  await client.request("/healthz");
  const library = await post("/api/v1/libraries", {
    name: `Smoke fixture ${randomUUID()}`,
  });
  const source = await post(`/api/v1/libraries/${id(library.id)}/sources`, {
    name: "Isolated synthetic fixture",
    kind: "filesystem",
    locator: "/media",
    enabled: true,
  });
  const scan = await post(`/api/v1/libraries/${id(library.id)}/scans`, {}, [
    202,
  ]);
  await poll(
    `/api/v1/libraries/${id(library.id)}/scans/${id(scan.id)}`,
    (value) => value.status === "completed",
  );
  const scenes = await poll(
    `/api/v1/libraries/${id(library.id)}/scenes?limit=100`,
    (value) => value.items?.length > 0,
  );
  const sceneID = scenes.items[0].id;
  const thumbnail = await waitForAutomaticArtwork(client, library.id, sceneID, Math.max(1, deadline-Date.now()));
  await verifyArtwork(client, thumbnail.url);
  const plan = await post(
    `/api/v1/scenes/${id(sceneID)}/playback-plans`,
    {
      capabilities: {
        containers: ["mp4", "mov,mp4,m4a,3gp,3g2,mj2"],
        videoCodecs: ["h264", "mpeg4"],
        audioCodecs: ["aac"],
        subtitleFormats: ["webvtt"],
        hdrFormats: ["sdr"],
        maxWidth: 1920,
        maxHeight: 1080,
        maxBitrate: 20000000,
        projections: ["rectilinear"],
        stereoLayouts: ["mono"],
        vrViewModes: ["viewport_2d"],
        preferredSourceIds: [],
        allowRemux: true,
        allowTranscode: true,
      },
    },
    [200],
  );
  await poll(
    `/api/v1/playback-sessions/${id(plan.sessionId)}`,
    (value) => value.status === "ready",
  );
  const masterURL = new URL(
    `/api/v1/playback-sessions/${id(plan.sessionId)}/master.m3u8`,
    client.base,
  );
  const master = await client.request(masterURL, {}, [200], "text");
  const resource = (text) =>
    text
      .split(/\r?\n/)
      .map((line) => line.trim())
      .find((line) => line && !line.startsWith("#"));
  if (!master.startsWith("#EXTM3U") || !resource(master))
    throw new Error("Invalid HLS master");
  const playlistURL = new URL(resource(master), masterURL);
  const playlist = await client.request(playlistURL, {}, [200], "text");
  if (!playlist.startsWith("#EXTM3U") || !resource(playlist))
    throw new Error("Invalid HLS playlist");
  const segment = await client.request(
    new URL(resource(playlist), playlistURL),
    {},
    [200],
    "bytes",
    16 * 1024 * 1024,
  );
  if (
    segment.bytes.length === 0 ||
    !/^(video\/|application\/octet-stream)/.test(segment.type)
  )
    throw new Error("Invalid HLS segment");
  const assets = await poll(`/api/v1/libraries/${id(library.id)}/generated-assets?limit=100`,
    (value) => ["thumbnail", "preview", "sprite", "vtt", "perceptual_fingerprint"].every((type) =>
      value.items?.some((asset) => asset.type === type && asset.status === "ready")) && value.items.every((asset) => asset.status === "ready"));
  const files = await client.request(`/api/v1/libraries/${id(library.id)}/files?limit=200`);
  if (files.nextCursor || !files.items.length || files.items.some((file) => file.inspection.status !== "completed"))
    throw new Error("Fixture file inspections did not finish");
  const images = await client.request(`/api/v1/libraries/${id(library.id)}/images?limit=1`);
  if (images.total !== 0) throw new Error("Generated artwork entered the Images library");
  // Exercise the browser gateway too: direct Server tests cannot prove its route allowlist.
  const processing = await client.request(`/api/v1/libraries/${id(library.id)}/processing`);
  if (processing.inspections.ready !== files.items.length || processing.thumbnails.ready !== scenes.items.length ||
      [processing.inspections, processing.thumbnails].some((counts) => counts.pending || counts.running || counts.failed) ||
      processing.failures.length)
    throw new Error("Fixture processing summary does not reflect completed work");
  return {
    libraryId: library.id,
    sourceId: source.id,
    sceneId: sceneID,
    artwork: "verified",
    playback: "delivered",
    processing,
    mode: "isolated-fixture",
    assets: assetSnapshot(assets.items),
    files: fileSnapshot(files.items),
  };
}

async function main() {
  const fixture =
    process.env.SMOKE_FIXTURE_MODE === "isolated" &&
    process.env.SMOKE_VERIFY_ONLY !== "true";
  if (
    fixture &&
    process.env.SMOKE_FIXTURE_ACK !== "disposable-database-and-media"
  )
    throw new Error(
      "Fixture smoke requires a disposable database and media acknowledgement",
    );
  const client = createSmokeClient({
    base: process.env.SMOKE_BASE_URL || "http://127.0.0.1:3000",
    readonly: !fixture,
    cookie: process.env.SMOKE_AUTH_COOKIE || "",
  });
  const timeout = Number(process.env.SMOKE_TIMEOUT_MS || 180000);
  if (!Number.isFinite(timeout) || timeout < 1000 || timeout > 600000)
    throw new Error("Invalid smoke timeout");
  const resumed = fixture && process.env.SMOKE_FIXTURE_RESUME === "true";
  const result = resumed
    ? await verifyFixtureRescan(client, JSON.parse(process.env.SMOKE_FIXTURE_PREVIOUS_RESULT || "null"), timeout)
    : fixture ? await runFixture(client, timeout)
    : await verifyExistingScene(
        client,
        process.env.SMOKE_SCENE_ID,
        process.env.SMOKE_LIBRARY_ID,
      );
  if (resumed) await verifyExistingScene(client, result.sceneId, result.libraryId);
  console.log(JSON.stringify(result));
}

if (
  process.argv[1] &&
  import.meta.url === pathToFileURL(process.argv[1]).href
) {
  main().catch(() => {
    console.error(
      "Smoke verification failed. Check fixture configuration, server health, authorization and media availability.",
    );
    process.exitCode = 1;
  });
}
