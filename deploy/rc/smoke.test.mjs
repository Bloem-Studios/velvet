import test from "node:test";
import assert from "node:assert/strict";
import http from "node:http";
import { createSmokeClient, verifyExistingScene, waitForAutomaticArtwork, verifyFixtureRescan } from "./smoke.mjs";

test("restart rescan preserves asset jobs and rejects duplicate generation", async () => {
  const assets = [{ id: "asset", type: "thumbnail", jobId: "job", status: "ready", attemptCount: 1, checksum: "digest" }];
  const files = [{ id: "file", blobId: "blob", inspection: { status: "completed", attemptCount: 1 } }];
  for (const duplicate of [false, true]) {
    const writes = [];
    const client = { request: async (path, options = {}) => {
      if (options.method === "POST") { writes.push(path); return { id: "rescan" }; }
      if (path.endsWith("/libraries/library")) return { name: "Smoke fixture disposable" };
      if (path.includes("/scans/")) return { status: "completed", observedFiles: 1, unchangedFiles: 1, newFiles: 0, changedFiles: 0, hashedFiles: 0, missingFiles: 0, failedFiles: 0, bytesHashed: 0 };
      if (path.includes("/files")) return { items: files, nextCursor: null };
      if (path.includes("/generated-assets")) return { items: duplicate && writes.length ? [...assets, { ...assets[0], id: "duplicate" }] : assets };
      throw new Error(`Unexpected path ${path}`);
    }};
    const previous = { mode: "isolated-fixture", libraryId: "library", sceneId: "scene", assets, files: [{ id: "file", blobId: "blob", status: "completed", attemptCount: 1 }] };
    if (duplicate) await assert.rejects(verifyFixtureRescan(client, previous, 1000, 0), /duplicate|changed/);
    else await verifyFixtureRescan(client, previous, 1000, 0);
    assert.deepEqual(writes, ["/api/v1/libraries/library/scans"]);
  }
});

test("fixture waits for automatic artwork without a generation request", async (t) => {
  const requests = [];
  let polls = 0;
  const base = await server(t, (req, res) => {
    requests.push([req.method, req.url]);
    res.setHeader("Content-Type", "application/json");
    const states = ["missing", "failed", "pending", "ready"];
    const status = states[polls++];
    res.end(JSON.stringify(status === "ready" ? { status, assetId: "asset", url: "/image" } : { status }));
  });
  const result = await waitForAutomaticArtwork(createSmokeClient({ base }), "library", "scene", 15000);
  assert.equal(result.assetId, "asset");
  assert.equal(requests.length, 4);
  assert.ok(requests.every(([method, url]) => method === "GET" && url === "/api/v1/libraries/library/artwork/scene/scene/cover"));
});

async function server(t, handler) {
  const instance = http.createServer(handler);
  await new Promise((resolve) => instance.listen(0, "127.0.0.1", resolve));
  t.after(() => {
    instance.closeAllConnections();
    instance.close();
  });
  return `http://127.0.0.1:${instance.address().port}`;
}

test("production verification reads existing bytes without any mutation", async (t) => {
  const requests = [];
  const base = await server(t, (req, res) => {
    requests.push([req.method, req.url]);
    if (req.url === "/artwork") {
      res.setHeader("Content-Type", "image/jpeg");
      return res.end(Buffer.from([255, 216, 255, 217]));
    }
    if (req.url.endsWith("/original")) {
      res.writeHead(206, {
        "Content-Type": "video/mp4",
        "Content-Range": "bytes 0-3/4",
      });
      return res.end("data");
    }
    res.setHeader("Content-Type", "application/json");
    res.end(
      JSON.stringify(
        req.url === "/healthz"
          ? { status: "ok" }
          : {
              id: "scene",
              library: { id: "library" },
              artworkUrl: "/artwork",
              editions: [
                {
                  presentations: [
                    { renditions: [{ id: "rendition", blob: { id: "blob" } }] },
                  ],
                },
              ],
            },
      ),
    );
  });
  const client = createSmokeClient({ base });
  await verifyExistingScene(client, "scene");
  assert.equal(requests.length, 4);
  assert.ok(requests.every(([method]) => method === "GET"));
  await assert.rejects(
    client.request("/mutate", { method: "POST" }),
    /read-only/,
  );
  assert.equal(requests.length, 4);
});

test("client refuses cross-origin URLs and redirects without leaking credentials", async (t) => {
  let called = 0;
  const foreign = await server(t, (_req, res) => {
    called++;
    res.end("secret");
  });
  const base = await server(t, (_req, res) => {
    res.writeHead(302, { Location: foreign });
    res.end();
  });
  const client = createSmokeClient({ base, cookie: "private" });
  await assert.rejects(client.request(foreign), /same origin/);
  await assert.rejects(client.request("/redirect"), /HTTP 302/);
  assert.equal(called, 0);
});

test("client bounds stalled and oversized responses", async (t) => {
  const base = await server(t, (req, res) => {
    if (req.url === "/stall") return;
    res.setHeader("Content-Type", "text/html");
    res.end("x".repeat(128));
  });
  const client = createSmokeClient({ base, timeoutMs: 50, maxBytes: 32 });
  await assert.rejects(client.request("/large"), /byte limit/);
  await assert.rejects(client.request("/stall"), /timed out/);
});

test("production verification rejects HTML pretending to be artwork", async (t) => {
  const base = await server(t, (req, res) => {
    if (req.url === "/artwork") {
      res.setHeader("Content-Type", "image/jpeg");
      return res.end("<html>not an image</html>");
    }
    res.setHeader("Content-Type", "application/json");
    res.end(
      JSON.stringify(
        req.url === "/healthz"
          ? { status: "ok" }
          : {
              id: "scene",
              library: { id: "library" },
              artworkUrl: "/artwork",
              editions: [],
            },
      ),
    );
  });
  await assert.rejects(
    verifyExistingScene(createSmokeClient({ base }), "scene"),
    /signature/,
  );
});
