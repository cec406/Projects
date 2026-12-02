export const SCHEMA_VERSION = 1;
export const MAX_ACTIVITY = 500;

export const CHECK_DEFINITIONS = Object.freeze([
  Object.freeze({
    id: "package-staged",
    label: "Package staged",
    description: "The release package is available on site-local media or storage.",
  }),
  Object.freeze({
    id: "checksums-verified",
    label: "Checksums verified",
    description: "Package integrity was checked against a trusted manifest.",
  }),
  Object.freeze({
    id: "restore-point",
    label: "Restore point captured",
    description: "A restorable backup or snapshot has been verified.",
  }),
  Object.freeze({
    id: "operator-smoke-test",
    label: "Operator smoke test",
    description: "A site operator exercised the critical field workflow.",
  }),
  Object.freeze({
    id: "rollback-owner",
    label: "Rollback owner assigned",
    description: "A named operator accepts responsibility for rollback execution.",
  }),
]);

export const STATUSES = Object.freeze([
  Object.freeze({ id: "draft", label: "Preparing" }),
  Object.freeze({ id: "ready", label: "Ready" }),
  Object.freeze({ id: "deployed", label: "Deployed" }),
  Object.freeze({ id: "rolled-back", label: "Rolled back" }),
]);

const STATUS_IDS = new Set(STATUSES.map((status) => status.id));
const CHECK_IDS = new Set(CHECK_DEFINITIONS.map((check) => check.id));
const TRANSITIONS = Object.freeze({
  draft: new Set(["ready"]),
  ready: new Set(["draft", "deployed"]),
  deployed: new Set(["rolled-back"]),
  "rolled-back": new Set(["draft"]),
});
const READINESS_STATUSES = new Set(["ready", "deployed"]);
const LIMITS = Object.freeze({
  name: 100,
  site: 100,
  version: 50,
  owner: 100,
  actor: 100,
  evidence: 2000,
  note: 2000,
});

export class DomainError extends Error {
  constructor(code, message, { status = 400, details } = {}) {
    super(message);
    this.name = "DomainError";
    this.code = code;
    this.status = status;
    if (details !== undefined) this.details = details;
  }
}

export function initialState() {
  return { schemaVersion: SCHEMA_VERSION, revision: 0, releases: [], activity: [] };
}

export function createRelease(input, { id = makeId(), now = timestamp() } = {}) {
  assertObject(input, "Release payload");
  const release = {
    id: validId(id, "Release id"),
    name: requiredText(input.name, "name", LIMITS.name),
    site: requiredText(input.site, "site", LIMITS.site),
    version: requiredText(input.version, "version", LIMITS.version),
    owner: requiredText(input.owner, "owner", LIMITS.owner),
    status: "draft",
    revision: 1,
    createdAt: validTimestamp(now),
    updatedAt: now,
    handoff: "",
    checks: CHECK_DEFINITIONS.map((definition) => ({
      id: definition.id,
      complete: false,
      evidence: "",
      updatedAt: null,
      updatedBy: "",
    })),
  };
  return release;
}

export function recordCheck(release, checkId, input, { now = timestamp() } = {}) {
  assertRelease(release);
  assertObject(input, "Check payload");
  assertRevision(release, input.expectedRevision);
  if (!CHECK_IDS.has(checkId)) {
    throw new DomainError("CHECK_NOT_FOUND", "Unknown readiness check.", { status: 404 });
  }
  if (release.status !== "draft") {
    throw new DomainError(
      "RELEASE_LOCKED",
      "Reopen the release before changing readiness evidence.",
      { status: 409 },
    );
  }
  if (typeof input.complete !== "boolean") {
    throw new DomainError("VALIDATION_ERROR", "complete must be true or false.");
  }

  const actor = optionalText(input.actor, "actor", LIMITS.actor) || "Unknown operator";
  const evidence = optionalText(input.evidence, "evidence", LIMITS.evidence);
  if (input.complete && !evidence) {
    throw new DomainError(
      "EVIDENCE_REQUIRED",
      "Add evidence before completing this readiness check.",
      { details: { checkId } },
    );
  }

  const next = clone(release);
  const check = next.checks.find((candidate) => candidate.id === checkId);
  check.complete = input.complete;
  check.evidence = input.complete ? evidence : "";
  check.updatedAt = validTimestamp(now);
  check.updatedBy = actor;
  next.revision += 1;
  next.updatedAt = now;
  return next;
}

export function transitionStatus(release, input, { now = timestamp() } = {}) {
  assertRelease(release);
  assertObject(input, "Transition payload");
  assertRevision(release, input.expectedRevision);
  const target = requiredText(input.status, "status", 30);
  if (!STATUS_IDS.has(target)) {
    throw new DomainError("VALIDATION_ERROR", "Unknown release status.");
  }
  if (!TRANSITIONS[release.status].has(target)) {
    throw new DomainError(
      "INVALID_TRANSITION",
      `A ${statusLabel(release.status)} release cannot move directly to ${statusLabel(target)}.`,
      {
        status: 409,
        details: { from: release.status, to: target, allowed: allowedTransitions(release.status) },
      },
    );
  }

  const actor = optionalText(input.actor, "actor", LIMITS.actor) || "Unknown operator";
  const note = optionalText(input.note, "note", LIMITS.note);
  if (READINESS_STATUSES.has(target)) {
    const state = readiness(release);
    if (!state.ready) {
      throw new DomainError(
        "READINESS_BLOCKED",
        "All required checks need evidence before this transition.",
        { status: 409, details: { reasons: state.reasons, checks: state.checks } },
      );
    }
  }

  const next = clone(release);
  next.status = target;
  next.handoff = note;
  next.revision += 1;
  next.updatedAt = validTimestamp(now);
  next.lastTransition = { from: release.status, to: target, actor, at: now };
  return next;
}

export function readiness(release) {
  assertRelease(release, { requireEvidence: false });
  const checks = CHECK_DEFINITIONS.map((definition) => {
    const record = release.checks.find((check) => check.id === definition.id);
    const hasEvidence = Boolean(record?.complete && record.evidence.trim());
    return {
      ...definition,
      ...record,
      satisfied: hasEvidence,
      blockedReason: hasEvidence ? null : evidenceReason(definition, record),
    };
  });
  const reasons = checks.filter((check) => !check.satisfied).map((check) => check.blockedReason);
  return {
    ready: reasons.length === 0,
    completeCount: checks.length - reasons.length,
    requiredCount: checks.length,
    reasons,
    checks,
  };
}

export function allowedTransitions(status) {
  return [...(TRANSITIONS[status] || [])];
}

export function statusLabel(status) {
  return STATUSES.find((candidate) => candidate.id === status)?.label || status;
}

export function activityEntry(input, { id = makeId(), now = timestamp() } = {}) {
  assertObject(input, "Activity entry");
  return {
    id: validId(id, "Activity id"),
    at: validTimestamp(now),
    revision: positiveInteger(input.revision, "Activity revision"),
    releaseId: validId(input.releaseId, "Release id"),
    releaseName: requiredText(input.releaseName, "releaseName", LIMITS.name),
    actor: optionalText(input.actor, "actor", LIMITS.actor) || "Unknown operator",
    action: requiredText(input.action, "action", 50),
    summary: requiredText(input.summary, "summary", 300),
    note: optionalText(input.note, "note", LIMITS.note),
  };
}

export function filterReleases(releases, { query = "", status = "", site = "" } = {}) {
  if (!Array.isArray(releases)) throw new TypeError("releases must be an array");
  const needle = String(query).trim().toLocaleLowerCase();
  return releases.filter((release) => {
    if (status && release.status !== status) return false;
    if (site && release.site !== site) return false;
    if (!needle) return true;
    return [release.name, release.site, release.version, release.owner]
      .some((value) => value.toLocaleLowerCase().includes(needle));
  });
}

export function validateState(state) {
  assertObject(state, "State");
  if (state.schemaVersion !== SCHEMA_VERSION) {
    throw new DomainError("INVALID_STATE", "Unsupported data schema version.", { status: 500 });
  }
  if (!Number.isSafeInteger(state.revision) || state.revision < 0) {
    throw new DomainError("INVALID_STATE", "State revision is invalid.", { status: 500 });
  }
  if (!Array.isArray(state.releases) || !Array.isArray(state.activity)) {
    throw new DomainError("INVALID_STATE", "State collections are invalid.", { status: 500 });
  }
  const releaseIds = new Set();
  for (const release of state.releases) {
    assertRelease(release);
    if (releaseIds.has(release.id)) {
      throw new DomainError("INVALID_STATE", "Duplicate release id in state.", { status: 500 });
    }
    releaseIds.add(release.id);
  }
  for (const entry of state.activity) {
    if (!entry || typeof entry !== "object" || !releaseIds.has(entry.releaseId)) {
      throw new DomainError("INVALID_STATE", "Activity references an unknown release.", { status: 500 });
    }
    validId(entry.id, "Activity id");
    validTimestamp(entry.at);
    positiveInteger(entry.revision, "Activity revision");
    requiredText(entry.action, "action", 50);
    requiredText(entry.summary, "summary", 300);
  }
  return state;
}

export function assertRevision(release, expectedRevision) {
  if (expectedRevision === undefined || expectedRevision === null) {
    throw new DomainError("REVISION_REQUIRED", "expectedRevision is required.", { status: 428 });
  }
  if (!Number.isSafeInteger(expectedRevision) || expectedRevision < 1) {
    throw new DomainError("VALIDATION_ERROR", "expectedRevision must be a positive integer.");
  }
  if (expectedRevision !== release.revision) {
    throw new DomainError(
      "STALE_REVISION",
      "This release changed after your copy was loaded. Refresh and try again.",
      { status: 409, details: { expectedRevision, actualRevision: release.revision } },
    );
  }
}

function evidenceReason(definition, record) {
  if (!record?.complete) return `${definition.label}: not completed`;
  return `${definition.label}: evidence required`;
}

function assertRelease(release, { requireEvidence = true } = {}) {
  assertObject(release, "Release");
  validId(release.id, "Release id");
  requiredText(release.name, "name", LIMITS.name);
  requiredText(release.site, "site", LIMITS.site);
  requiredText(release.version, "version", LIMITS.version);
  requiredText(release.owner, "owner", LIMITS.owner);
  if (!STATUS_IDS.has(release.status)) {
    throw new DomainError("INVALID_STATE", "Release status is invalid.", { status: 500 });
  }
  positiveInteger(release.revision, "Release revision");
  validTimestamp(release.createdAt);
  validTimestamp(release.updatedAt);
  if (!Array.isArray(release.checks) || release.checks.length !== CHECK_DEFINITIONS.length) {
    throw new DomainError("INVALID_STATE", "Release checks are invalid.", { status: 500 });
  }
  const ids = new Set();
  for (const check of release.checks) {
    if (!check || !CHECK_IDS.has(check.id) || ids.has(check.id) || typeof check.complete !== "boolean") {
      throw new DomainError("INVALID_STATE", "Release check record is invalid.", { status: 500 });
    }
    ids.add(check.id);
    if (typeof check.evidence !== "string" || check.evidence.length > LIMITS.evidence) {
      throw new DomainError("INVALID_STATE", "Check evidence is invalid.", { status: 500 });
    }
    if (requireEvidence && check.complete && !check.evidence.trim()) {
      throw new DomainError("INVALID_STATE", "Completed check has no evidence.", { status: 500 });
    }
  }
}

function assertObject(value, label) {
  if (!value || typeof value !== "object" || Array.isArray(value)) {
    throw new DomainError("VALIDATION_ERROR", `${label} must be a JSON object.`);
  }
}

function requiredText(value, field, maximum) {
  if (typeof value !== "string" || !value.trim()) {
    throw new DomainError("VALIDATION_ERROR", `${field} is required.`, { details: { field } });
  }
  const result = value.trim();
  if (result.length > maximum) {
    throw new DomainError("VALIDATION_ERROR", `${field} must be ${maximum} characters or fewer.`, {
      details: { field, maximum },
    });
  }
  return result;
}

function optionalText(value, field, maximum) {
  if (value === undefined || value === null || (typeof value === "string" && !value.trim())) return "";
  return requiredText(value, field, maximum);
}

function validId(value, field) {
  if (typeof value !== "string" || !/^[a-zA-Z0-9_-]{8,80}$/.test(value)) {
    throw new DomainError("VALIDATION_ERROR", `${field} is invalid.`);
  }
  return value;
}

function validTimestamp(value) {
  if (typeof value !== "string" || !Number.isFinite(Date.parse(value))) {
    throw new DomainError("VALIDATION_ERROR", "Timestamp is invalid.");
  }
  return value;
}

function positiveInteger(value, field) {
  if (!Number.isSafeInteger(value) || value < 1) {
    throw new DomainError("VALIDATION_ERROR", `${field} must be a positive integer.`);
  }
  return value;
}

function timestamp() {
  return new Date().toISOString();
}

function makeId() {
  if (!globalThis.crypto?.randomUUID) {
    throw new Error("A secure randomUUID implementation is required.");
  }
  return globalThis.crypto.randomUUID();
}

function clone(value) {
  return structuredClone(value);
}
