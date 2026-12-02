import test from "node:test";
import assert from "node:assert/strict";
import {
  CHECK_DEFINITIONS,
  DomainError,
  activityEntry,
  allowedTransitions,
  createRelease,
  filterReleases,
  initialState,
  readiness,
  recordCheck,
  transitionStatus,
  validateState,
} from "../shared/domain.js";
import { NOW, completeRelease, releaseFixture } from "./helpers.js";

function expectDomain(code, operation) {
  assert.throws(operation, (error) => {
    assert.ok(error instanceof DomainError);
    assert.equal(error.code, code);
    return true;
  });
}

test("createRelease normalizes identity fields and creates all required checks", () => {
  const release = createRelease({
    name: "  Relay firmware  ",
    site: " North Ridge ",
    version: " 4.8.2 ",
    owner: " Mara Ellis ",
  }, { id: "release-test-001", now: NOW });
  assert.equal(release.name, "Relay firmware");
  assert.equal(release.site, "North Ridge");
  assert.equal(release.version, "4.8.2");
  assert.equal(release.owner, "Mara Ellis");
  assert.equal(release.status, "draft");
  assert.equal(release.revision, 1);
  assert.equal(release.createdAt, NOW);
  assert.deepEqual(release.checks.map((check) => check.id), CHECK_DEFINITIONS.map((check) => check.id));
  assert.ok(release.checks.every((check) => !check.complete && check.evidence === ""));
  assert.equal(readiness(release).ready, false);
  assert.equal(readiness(release).completeCount, 0);
});

test("createRelease rejects missing, blank, oversized, and non-object input", () => {
  expectDomain("VALIDATION_ERROR", () => createRelease(null));
  for (const field of ["name", "site", "version", "owner"]) {
    expectDomain("VALIDATION_ERROR", () => createRelease({
      name: "Release", site: "Site", version: "1", owner: "Owner", [field]: "  ",
    }));
  }
  expectDomain("VALIDATION_ERROR", () => createRelease({
    name: "x".repeat(101), site: "Site", version: "1", owner: "Owner",
  }));
});

test("evidence is mandatory to complete a check and updates are immutable", () => {
  const original = releaseFixture();
  expectDomain("EVIDENCE_REQUIRED", () => recordCheck(original, "package-staged", {
    complete: true,
    evidence: "  ",
    actor: "Operator",
    expectedRevision: 1,
  }));
  const next = recordCheck(original, "package-staged", {
    complete: true,
    evidence: "  USB-RIDGE-04; staged package hash 91ad  ",
    actor: " Mara ",
    expectedRevision: 1,
  }, { now: NOW });
  assert.equal(original.revision, 1);
  assert.equal(original.checks[0].complete, false);
  assert.equal(next.revision, 2);
  assert.equal(next.checks[0].complete, true);
  assert.equal(next.checks[0].evidence, "USB-RIDGE-04; staged package hash 91ad");
  assert.equal(next.checks[0].updatedBy, "Mara");
  assert.equal(readiness(next).completeCount, 1);
});

test("clearing a check removes its evidence and requires a new verification", () => {
  const complete = recordCheck(releaseFixture(), "package-staged", {
    complete: true, evidence: "Package on disk A", expectedRevision: 1,
  });
  const cleared = recordCheck(complete, "package-staged", {
    complete: false, evidence: "ignored", expectedRevision: 2,
  });
  assert.equal(cleared.checks[0].complete, false);
  assert.equal(cleared.checks[0].evidence, "");
  assert.equal(readiness(cleared).completeCount, 0);
});

test("check validation rejects unknown checks, non-boolean toggles, and stale revisions", () => {
  const release = releaseFixture();
  expectDomain("CHECK_NOT_FOUND", () => recordCheck(release, "not-a-check", {
    complete: false, expectedRevision: 1,
  }));
  expectDomain("VALIDATION_ERROR", () => recordCheck(release, "package-staged", {
    complete: "yes", expectedRevision: 1,
  }));
  expectDomain("REVISION_REQUIRED", () => recordCheck(release, "package-staged", { complete: false }));
  assert.throws(() => recordCheck(release, "package-staged", {
    complete: false, expectedRevision: 99,
  }), (error) => {
    assert.equal(error.code, "STALE_REVISION");
    assert.equal(error.status, 409);
    assert.deepEqual(error.details, { expectedRevision: 99, actualRevision: 1 });
    return true;
  });
});

test("readiness explains every missing check and detects completed checks without evidence", () => {
  const release = releaseFixture();
  const state = readiness(release);
  assert.equal(state.requiredCount, 5);
  assert.equal(state.reasons.length, 5);
  assert.match(state.reasons[0], /Package staged: not completed/);
  release.checks[0].complete = true;
  assert.match(readiness(release).reasons[0], /evidence required/);
});

test("ready and deployed transitions are blocked until all evidence is present", () => {
  const draft = releaseFixture();
  assert.throws(() => transitionStatus(draft, { status: "ready", expectedRevision: 1 }), (error) => {
    assert.equal(error.code, "READINESS_BLOCKED");
    assert.equal(error.status, 409);
    assert.equal(error.details.reasons.length, 5);
    return true;
  });
  const complete = completeRelease(draft);
  const ready = transitionStatus(complete, {
    status: "ready", actor: "Mara", note: "Weather window at 14:00Z", expectedRevision: complete.revision,
  });
  assert.equal(ready.status, "ready");
  assert.equal(ready.handoff, "Weather window at 14:00Z");
  assert.equal(ready.revision, complete.revision + 1);
  assert.deepEqual(allowedTransitions("ready"), ["draft", "deployed"]);
  const deployed = transitionStatus(ready, { status: "deployed", expectedRevision: ready.revision });
  assert.equal(deployed.status, "deployed");
  const rolledBack = transitionStatus(deployed, { status: "rolled-back", expectedRevision: deployed.revision });
  assert.equal(rolledBack.status, "rolled-back");
  const reopened = transitionStatus(rolledBack, { status: "draft", expectedRevision: rolledBack.revision });
  assert.equal(reopened.status, "draft");
});

test("illegal transitions and non-draft evidence changes are rejected", () => {
  const draft = releaseFixture();
  expectDomain("INVALID_TRANSITION", () => transitionStatus(draft, { status: "deployed", expectedRevision: 1 }));
  expectDomain("VALIDATION_ERROR", () => transitionStatus(draft, { status: "launched", expectedRevision: 1 }));
  const ready = transitionStatus(completeRelease(draft), { status: "ready", expectedRevision: 6 });
  expectDomain("RELEASE_LOCKED", () => recordCheck(ready, "package-staged", {
    complete: false, expectedRevision: ready.revision,
  }));
  const reopened = transitionStatus(ready, { status: "draft", expectedRevision: ready.revision });
  assert.equal(reopened.status, "draft");
  assert.equal(recordCheck(reopened, "package-staged", {
    complete: false, expectedRevision: reopened.revision,
  }).status, "draft");
});

test("transition concurrency is checked before readiness or transition rules", () => {
  const release = completeRelease(releaseFixture());
  expectDomain("STALE_REVISION", () => transitionStatus(release, {
    status: "ready", expectedRevision: release.revision - 1,
  }));
  expectDomain("REVISION_REQUIRED", () => transitionStatus(release, { status: "ready" }));
});

test("release filters combine query, status, and exact site", () => {
  const ridge = releaseFixture();
  const harbor = releaseFixture({ id: "release-test-002", name: "Power controller", site: "Greyhaven", owner: "Inez Park" });
  const ready = transitionStatus(completeRelease(harbor), { status: "ready", expectedRevision: 6 });
  assert.deepEqual(filterReleases([ridge, ready], { query: "inez" }).map((release) => release.id), [ready.id]);
  assert.deepEqual(filterReleases([ridge, ready], { status: "ready", site: "Greyhaven" }).map((release) => release.id), [ready.id]);
  assert.deepEqual(filterReleases([ridge, ready], { query: "missing" }), []);
  assert.equal(filterReleases([ridge, ready]).length, 2);
});

test("state validation accepts a consistent state and rejects corruption", () => {
  const release = releaseFixture();
  const state = initialState();
  state.revision = 1;
  state.releases.push(release);
  state.activity.push(activityEntry({
    id: "activity-test-001",
    at: NOW,
    revision: 1,
    releaseId: release.id,
    releaseName: release.name,
    actor: "Mara",
    action: "release.created",
    summary: "Created release",
  }));
  assert.equal(validateState(state), state);
  const corrupt = structuredClone(state);
  corrupt.releases[0].status = "unknown";
  expectDomain("INVALID_STATE", () => validateState(corrupt));
  const orphan = structuredClone(state);
  orphan.activity[0].releaseId = "release-other-999";
  expectDomain("INVALID_STATE", () => validateState(orphan));
  const unsupported = structuredClone(state);
  unsupported.schemaVersion = 999;
  expectDomain("INVALID_STATE", () => validateState(unsupported));
});
