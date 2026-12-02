import test, { after, before } from "node:test";
import assert from "node:assert/strict";
import { readFile, rm } from "node:fs/promises";
import path from "node:path";
import { createReleaseServer } from "../src/http.js";
import { CHECK_DEFINITIONS } from "../shared/domain.js";
import { payload, testDirectory } from "./helpers.js";

let directory;
let application;
let base;

before(async () => {
  directory = await testDirectory("api-");
  application = await createReleaseServer({
    dataFile: path.join(directory, "board.json"),
    heartbeatInterval: 25,
  });
  const address = await application.listen(0, "127.0.0.1");
  base = `http://127.0.0.1:${address.port}`;
});

after(async () => {
  await application.close();
  await rm(directory, { recursive: true, force: true });
});

async function api(route, options = {}) {
  const response = await fetch(`${base}${route}`, options);
  const body = await response.json();
  return { response, body };
}

async function createRelease(overrides = {}) {
  const { response, body } = await api("/api/releases", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(payload(overrides)),
  });
  assert.equal(response.status, 201);
  assert.match(response.headers.get("location"), /^\/api\/releases\//);
  return body.release;
}

async function completeAll(release) {
  let current = release;
  for (const definition of CHECK_DEFINITIONS) {
    const { response, body } = await api(`/api/releases/${release.id}/checks/${definition.id}`, {
      method: "PATCH",
      headers: { "Content-Type": "application/json; charset=utf-8" },
      body: JSON.stringify({
        complete: true,
        evidence: `Signed verification ${definition.id}`,
        actor: "API tester",
        expectedRevision: current.revision,
      }),
    });
    assert.equal(response.status, 200);
    current = body.release;
  }
  return current;
}

test("health, state, and shared/static assets are served with secure headers", async () => {
  const health = await api("/api/health");
  assert.equal(health.response.status, 200);
  assert.equal(health.body.ok, true);
  assert.equal(health.body.service, "release-board");
  assert.equal(health.response.headers.get("x-content-type-options"), "nosniff");
  assert.equal(health.response.headers.get("x-frame-options"), "DENY");
  assert.equal(health.response.headers.get("referrer-policy"), "no-referrer");
  assert.match(health.response.headers.get("content-security-policy"), /default-src 'self'/);
  assert.equal(health.response.headers.get("cache-control"), "no-store");

  const index = await fetch(`${base}/`);
  assert.equal(index.status, 200);
  assert.match(index.headers.get("content-type"), /^text\/html/);
  assert.match(await index.text(), /<title>Release Board/);
  const script = await fetch(`${base}/app.js`);
  assert.equal(script.status, 200);
  assert.match(script.headers.get("content-type"), /text\/javascript/);
  const domain = await fetch(`${base}/shared/domain.js`);
  assert.equal(domain.status, 200);
  assert.match(await domain.text(), /export function transitionStatus/);
  const state = await api("/api/state");
  assert.equal(state.body.checkDefinitions.length, 5);
  assert.equal(state.body.statuses.length, 4);
});

test("HEAD returns static metadata without a body and unknown files stay private", async () => {
  const head = await fetch(`${base}/styles.css`, { method: "HEAD" });
  assert.equal(head.status, 200);
  assert.ok(Number(head.headers.get("content-length")) > 1000);
  assert.equal(await head.text(), "");
  for (const route of ["/server.js", "/package.json", "/%2e%2e%2fserver.js", "/shared/domain.js/extra"]) {
    const response = await fetch(`${base}${route}`);
    assert.ok([400, 403, 404].includes(response.status), `${route}: ${response.status}`);
  }
});

test("release creation validates JSON media type, syntax, shape, size, and fields", async () => {
  const wrongType = await api("/api/releases", {
    method: "POST", headers: { "Content-Type": "text/plain" }, body: "{}",
  });
  assert.equal(wrongType.response.status, 415);
  assert.equal(wrongType.body.error.code, "UNSUPPORTED_MEDIA_TYPE");

  const malformed = await api("/api/releases", {
    method: "POST", headers: { "Content-Type": "application/json" }, body: "{bad",
  });
  assert.equal(malformed.response.status, 400);
  assert.equal(malformed.body.error.code, "INVALID_JSON");

  const array = await api("/api/releases", {
    method: "POST", headers: { "Content-Type": "application/json" }, body: "[]",
  });
  assert.equal(array.response.status, 400);

  const tooLarge = await api("/api/releases", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ name: "x".repeat(70 * 1024) }),
  });
  assert.equal(tooLarge.response.status, 413);
  assert.equal(tooLarge.body.error.code, "BODY_TOO_LARGE");

  const missing = await api("/api/releases", {
    method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify({ name: "Incomplete" }),
  });
  assert.equal(missing.response.status, 400);
  assert.equal(missing.body.error.code, "VALIDATION_ERROR");
});

test("release CRUD routes list, filter, and retrieve synthetic releases", async () => {
  const release = await createRelease({ name: "API relay", site: "Test Ridge", version: "9.1.0" });
  const other = await createRelease({ name: "API power", site: "Test Dock", owner: "Different Owner" });
  const detail = await api(`/api/releases/${release.id}`);
  assert.equal(detail.response.status, 200);
  assert.equal(detail.body.release.name, "API relay");
  assert.equal(detail.body.release.readiness.requiredCount, 5);

  const filtered = await api(`/api/releases?query=${encodeURIComponent(other.owner)}&status=draft&site=Test%20Dock`);
  assert.equal(filtered.body.releases.length, 1);
  assert.equal(filtered.body.releases[0].id, other.id);
  const missing = await api("/api/releases/release-missing-001");
  assert.equal(missing.response.status, 404);
  assert.equal(missing.body.error.code, "RELEASE_NOT_FOUND");
});

test("check endpoint requires revisions and evidence and accepts If-Match", async () => {
  const release = await createRelease({ name: "Revision checks" });
  const noRevision = await api(`/api/releases/${release.id}/checks/package-staged`, {
    method: "PATCH", headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ complete: false }),
  });
  assert.equal(noRevision.response.status, 428);
  assert.equal(noRevision.body.error.code, "REVISION_REQUIRED");

  const noEvidence = await api(`/api/releases/${release.id}/checks/package-staged`, {
    method: "PATCH", headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ complete: true, evidence: "", expectedRevision: 1 }),
  });
  assert.equal(noEvidence.response.status, 400);
  assert.equal(noEvidence.body.error.code, "EVIDENCE_REQUIRED");

  const stale = await api(`/api/releases/${release.id}/checks/package-staged`, {
    method: "PATCH", headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ complete: true, evidence: "Stale evidence", expectedRevision: 50 }),
  });
  assert.equal(stale.response.status, 409);
  assert.equal(stale.body.error.code, "STALE_REVISION");

  const headerUpdate = await api(`/api/releases/${release.id}/checks/package-staged`, {
    method: "PATCH", headers: { "Content-Type": "application/json", "If-Match": '"1"' },
    body: JSON.stringify({ complete: true, evidence: "Disk A / package.zip" }),
  });
  assert.equal(headerUpdate.response.status, 200);
  assert.equal(headerUpdate.body.release.revision, 2);

  const mismatch = await api(`/api/releases/${release.id}/checks/package-staged`, {
    method: "PATCH", headers: { "Content-Type": "application/json", "If-Match": "2" },
    body: JSON.stringify({ complete: false, expectedRevision: 1 }),
  });
  assert.equal(mismatch.response.status, 400);
  assert.equal(mismatch.body.error.code, "INVALID_REVISION");
});

test("status transitions report blocked reasons, persist, and lock evidence", async () => {
  const release = await createRelease({ name: "Transition gate" });
  const blocked = await api(`/api/releases/${release.id}/transitions`, {
    method: "POST", headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ status: "ready", expectedRevision: 1 }),
  });
  assert.equal(blocked.response.status, 409);
  assert.equal(blocked.body.error.code, "READINESS_BLOCKED");
  assert.equal(blocked.body.error.details.reasons.length, 5);

  const complete = await completeAll(release);
  const ready = await api(`/api/releases/${release.id}/transitions`, {
    method: "POST", headers: { "Content-Type": "application/json" },
    body: JSON.stringify({
      status: "ready", actor: "Shift lead", note: "Handoff accepted", expectedRevision: complete.revision,
    }),
  });
  assert.equal(ready.response.status, 200);
  assert.equal(ready.body.release.status, "ready");
  assert.equal(ready.body.release.handoff, "Handoff accepted");

  const locked = await api(`/api/releases/${release.id}/checks/package-staged`, {
    method: "PATCH", headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ complete: false, expectedRevision: ready.body.release.revision }),
  });
  assert.equal(locked.response.status, 409);
  assert.equal(locked.body.error.code, "RELEASE_LOCKED");

  const deployed = await api(`/api/releases/${release.id}/transitions`, {
    method: "POST", headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ status: "deployed", expectedRevision: ready.body.release.revision }),
  });
  assert.equal(deployed.body.release.status, "deployed");
});

test("JSON export contains durable state and an attachment header", async () => {
  const { response, body } = await api("/api/export");
  assert.equal(response.status, 200);
  assert.match(response.headers.get("content-disposition"), /attachment; filename="release-board-export.json"/);
  assert.equal(body.schemaVersion, 1);
  assert.ok(body.revision > 0);
  assert.ok(body.releases.length > 0);
  assert.ok(body.activity.length > 0);
  assert.equal(body.releases[0].readiness, undefined);
});

test("SSE emits an initial event, heartbeats, and committed change events", { timeout: 5000 }, async () => {
  const controller = new AbortController();
  const response = await fetch(`${base}/api/events`, { signal: controller.signal });
  assert.equal(response.status, 200);
  assert.match(response.headers.get("content-type"), /text\/event-stream/);
  const reader = response.body.getReader();
  const decoder = new TextDecoder();
  let received = "";
  const readUntil = async (pattern) => {
    const deadline = Date.now() + 3000;
    while (!pattern.test(received)) {
      assert.ok(Date.now() < deadline, `SSE did not receive ${pattern}; got ${received}`);
      const { done, value } = await reader.read();
      assert.equal(done, false);
      received += decoder.decode(value, { stream: true });
    }
  };
  try {
    await readUntil(/event: ready/);
    await readUntil(/: heartbeat/);
    const release = await createRelease({ name: "SSE witness" });
    await readUntil(/event: change/);
    assert.match(received, new RegExp(release.id));
    assert.match(received, /release.created/);
  } finally {
    controller.abort();
    await reader.cancel().catch(() => {});
  }
});

test("API and static methods are constrained and errors retain security headers", async () => {
  const wrongMethod = await api("/api/health", { method: "POST" });
  assert.equal(wrongMethod.response.status, 405);
  assert.equal(wrongMethod.response.headers.get("allow"), "GET");
  assert.equal(wrongMethod.response.headers.get("x-content-type-options"), "nosniff");
  const unknown = await api("/api/not-a-route");
  assert.equal(unknown.response.status, 404);
  assert.equal(unknown.body.error.code, "NOT_FOUND");
  const staticPost = await fetch(`${base}/app.js`, { method: "POST" });
  assert.equal(staticPost.status, 405);
  assert.equal(staticPost.headers.get("allow"), "GET, HEAD");
});

test("persistence on disk matches API state after all committed writes", async () => {
  await application.store.idle();
  const file = JSON.parse(await readFile(path.join(directory, "board.json"), "utf8"));
  const exported = application.store.exportState();
  assert.deepEqual(file, exported);
  assert.equal(file.revision, exported.revision);
});
