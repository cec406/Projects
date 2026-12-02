import test from "node:test";
import assert from "node:assert/strict";
import { readFile, readdir, rm, writeFile } from "node:fs/promises";
import path from "node:path";
import { ReleaseStore } from "../src/store.js";
import { CHECK_DEFINITIONS } from "../shared/domain.js";
import { payload, testDirectory } from "./helpers.js";

async function withDirectory(prefix, operation) {
  const directory = await testDirectory(prefix);
  try {
    return await operation(directory);
  } finally {
    await rm(directory, { recursive: true, force: true });
  }
}

test("store initializes a durable file and survives a clean restart", async () => {
  await withDirectory("restart-", async (directory) => {
    const file = path.join(directory, "nested", "board.json");
    const store = await ReleaseStore.open(file);
    assert.equal(store.snapshot().revision, 0);
    const created = await store.create(payload());
    assert.equal(created.revision, 1);
    await store.recordCheck(created.release.id, "package-staged", {
      complete: true,
      evidence: "Encrypted disk A, package 1.10.3",
      actor: "Inez Park",
      expectedRevision: 1,
    });
    await store.idle();

    const restarted = await ReleaseStore.open(file);
    assert.equal(restarted.snapshot().revision, 2);
    assert.deepEqual(restarted.exportState(), store.exportState());
    assert.equal(restarted.get(created.release.id).readiness.completeCount, 1);
    const raw = JSON.parse(await readFile(file, "utf8"));
    assert.equal(raw.schemaVersion, 1);
    assert.equal(raw.releases[0].checks[0].evidence, "Encrypted disk A, package 1.10.3");
    assert.equal(raw.activity.length, 2);
    assert.deepEqual((await readdir(path.dirname(file))).sort(), ["board.json"]);
  });
});

test("failed stale writes do not change memory or disk and do not poison the queue", async () => {
  await withDirectory("stale-", async (directory) => {
    const file = path.join(directory, "board.json");
    const store = await ReleaseStore.open(file);
    const { release } = await store.create(payload());
    const before = store.exportState();
    await assert.rejects(store.recordCheck(release.id, "package-staged", {
      complete: true, evidence: "Should not persist", expectedRevision: 99,
    }), { code: "STALE_REVISION" });
    assert.deepEqual(store.exportState(), before);
    assert.deepEqual(JSON.parse(await readFile(file, "utf8")), before);

    const result = await store.recordCheck(release.id, "package-staged", {
      complete: true, evidence: "Valid after stale attempt", expectedRevision: 1,
    });
    assert.equal(result.release.revision, 2);
    assert.equal(store.snapshot().revision, 2);
  });
});

test("concurrent mutations against one revision have exactly one winner", async () => {
  await withDirectory("concurrent-", async (directory) => {
    const store = await ReleaseStore.open(path.join(directory, "board.json"));
    const { release } = await store.create(payload());
    const attempts = ["package-staged", "checksums-verified"].map((checkId) => store.recordCheck(
      release.id,
      checkId,
      { complete: true, evidence: `Evidence for ${checkId}`, expectedRevision: 1 },
    ));
    const results = await Promise.allSettled(attempts);
    assert.equal(results.filter((result) => result.status === "fulfilled").length, 1);
    const rejected = results.find((result) => result.status === "rejected");
    assert.equal(rejected.reason.code, "STALE_REVISION");
    assert.equal(store.get(release.id).revision, 2);
    assert.equal(store.get(release.id).readiness.completeCount, 1);
    assert.equal(store.snapshot().revision, 2);
  });
});

test("independent releases serialize global revisions and preserve audit activity", async () => {
  await withDirectory("serial-", async (directory) => {
    const store = await ReleaseStore.open(path.join(directory, "board.json"));
    const first = await store.create(payload({ name: "First" }));
    const second = await store.create(payload({ name: "Second" }));
    await Promise.all([
      store.recordCheck(first.release.id, "package-staged", {
        complete: true, evidence: "First evidence", expectedRevision: 1,
      }),
      store.recordCheck(second.release.id, "restore-point", {
        complete: true, evidence: "Second evidence", expectedRevision: 1,
      }),
    ]);
    const state = store.snapshot();
    assert.equal(state.revision, 4);
    assert.equal(state.releases.length, 2);
    assert.equal(state.activity.length, 4);
    assert.equal(state.activity[0].revision, 4);
    assert.equal(state.activity[1].revision, 3);
    assert.ok(state.releases.every((release) => release.revision === 2));
  });
});

test("store lists combined filters and exports raw durable state", async () => {
  await withDirectory("filters-", async (directory) => {
    const store = await ReleaseStore.open(path.join(directory, "board.json"));
    await store.create(payload({ name: "Relay firmware", site: "North Ridge", owner: "Mara" }));
    await store.create(payload({ name: "Power controller", site: "Greyhaven", owner: "Inez" }));
    assert.equal(store.list({ query: "mara" }).length, 1);
    assert.equal(store.list({ site: "Greyhaven", status: "draft" })[0].name, "Power controller");
    assert.equal(store.list({ query: "none" }).length, 0);
    assert.equal(store.exportState().releases[0].readiness, undefined);
    assert.ok(store.list()[0].readiness);
  });
});

test("missing releases and malformed persistence fail explicitly", async () => {
  await withDirectory("errors-", async (directory) => {
    const file = path.join(directory, "board.json");
    const store = await ReleaseStore.open(file);
    assert.throws(() => store.get("release-missing-001"), { code: "RELEASE_NOT_FOUND" });
    await assert.rejects(store.transition("release-missing-001", {
      status: "ready", expectedRevision: 1,
    }), { code: "RELEASE_NOT_FOUND" });
    await writeFile(file, "{not json", "utf8");
    await assert.rejects(ReleaseStore.open(file), /Cannot parse data file/);
    await writeFile(file, JSON.stringify({ schemaVersion: 1, revision: 0, releases: "bad", activity: [] }));
    await assert.rejects(ReleaseStore.open(file), { code: "INVALID_STATE" });
  });
});

test("all five required checks can drive a durable ready transition", async () => {
  await withDirectory("ready-", async (directory) => {
    const file = path.join(directory, "board.json");
    const store = await ReleaseStore.open(file);
    const { release } = await store.create(payload());
    let revision = release.revision;
    for (const definition of CHECK_DEFINITIONS) {
      const result = await store.recordCheck(release.id, definition.id, {
        complete: true,
        evidence: `Verification record ${definition.id}`,
        expectedRevision: revision,
      });
      revision = result.release.revision;
    }
    const ready = await store.transition(release.id, {
      status: "ready", note: "Shift handoff accepted", expectedRevision: revision,
    });
    assert.equal(ready.release.status, "ready");
    assert.equal(ready.release.readiness.ready, true);
    const restarted = await ReleaseStore.open(file);
    assert.equal(restarted.get(release.id).status, "ready");
    assert.equal(restarted.get(release.id).handoff, "Shift handoff accepted");
  });
});
