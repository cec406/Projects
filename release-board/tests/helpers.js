import { mkdir, mkdtemp } from "node:fs/promises";
import path from "node:path";
import { fileURLToPath } from "node:url";
import { CHECK_DEFINITIONS, createRelease, recordCheck } from "../shared/domain.js";

export const NOW = "2026-12-01T12:00:00.000Z";

export function releaseFixture(overrides = {}) {
  return createRelease({
    name: "Relay firmware",
    site: "North Ridge",
    version: "4.8.2",
    owner: "Mara Ellis",
    ...overrides,
  }, { id: overrides.id || "release-test-001", now: NOW });
}

export function completeRelease(release, actor = "Test operator") {
  let next = release;
  for (const [index, definition] of CHECK_DEFINITIONS.entries()) {
    next = recordCheck(next, definition.id, {
      complete: true,
      evidence: `Verified artifact ${index + 1}`,
      actor,
      expectedRevision: next.revision,
    }, { now: new Date(Date.parse(NOW) + index * 1000).toISOString() });
  }
  return next;
}

export async function testDirectory(prefix) {
  const root = fileURLToPath(new URL("../.test-tmp/", import.meta.url));
  await mkdir(root, { recursive: true });
  return mkdtemp(path.join(root, prefix));
}

export function payload(overrides = {}) {
  return {
    name: "Harbor power controller",
    site: "Greyhaven Dock",
    version: "1.10.3",
    owner: "Inez Park",
    actor: "API tester",
    ...overrides,
  };
}
