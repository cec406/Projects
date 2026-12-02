import test from "node:test";
import assert from "node:assert/strict";
import { readFile, rm } from "node:fs/promises";
import path from "node:path";
import { ReleaseStore } from "../src/store.js";
import { payload, testDirectory } from "./helpers.js";

test("directory fsync failure after rename commits and warns without stale subsequent writes", async () => {
  const directory = await testDirectory("durability-");
  try {
    const file = path.join(directory, "board.json");
    const failure = Object.assign(new Error("injected directory sync failure"), { code: "EIO" });
    const warnings = [];
    const events = [];
    const store = await ReleaseStore.open(file, {
      syncDirectory: async () => { throw failure; },
      onDurabilityWarning: (error, warningFile) => warnings.push({ error, warningFile }),
    });
    assert.equal(warnings.length, 1, "initial file creation also reports uncertain durability");
    store.subscribe((event) => events.push(event));
    const created = await store.create(payload());
    assert.equal(created.revision, 1);
    assert.equal(events.length, 1);
    assert.equal(warnings.length, 2);
    assert.equal(warnings[1].error, failure);
    assert.equal(warnings[1].warningFile, file);
    assert.deepEqual(store.exportState(), JSON.parse(await readFile(file, "utf8")));

    const updated = await store.recordCheck(created.release.id, "package-staged", {
      complete: true, evidence: "Verified after warning", expectedRevision: 1,
    });
    assert.equal(updated.revision, 2);
    assert.equal(updated.release.revision, 2);
    assert.equal(events.length, 2);
    assert.equal(warnings.length, 3);
    assert.deepEqual(store.exportState(), JSON.parse(await readFile(file, "utf8")));
    const restarted = await ReleaseStore.open(file);
    assert.deepEqual(restarted.exportState(), store.exportState());
  } finally {
    await rm(directory, { recursive: true, force: true });
  }
});
