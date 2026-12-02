import {
  CHECK_DEFINITIONS,
  STATUSES,
  activityEntry,
  createRelease,
  initialState,
  readiness,
  recordCheck,
  transitionStatus,
  validateState,
} from "./shared/domain.js";

const STORAGE_KEY = "release-board.demo.v1";
const CHANNEL_NAME = "release-board-demo";

export function createDemoClient() {
  const channel = "BroadcastChannel" in globalThis ? new BroadcastChannel(CHANNEL_NAME) : null;
  const listeners = new Set();
  let state = load();

  const notify = () => {
    const event = { revision: state.revision };
    for (const listener of listeners) listener(event);
  };
  const onStorage = (event) => {
    if (event.key !== STORAGE_KEY || !event.newValue) return;
    try {
      state = JSON.parse(event.newValue);
      validateState(state);
      notify();
    } catch {
      // Ignore an incomplete or invalid write from another demo tab.
    }
  };
  globalThis.addEventListener("storage", onStorage);
  const onChannel = (event) => {
    if (event.data?.revision === state.revision) return;
    state = load();
    notify();
  };
  channel?.addEventListener("message", onChannel);

  function save(next) {
    localStorage.setItem(STORAGE_KEY, JSON.stringify(next));
    state = next;
    channel?.postMessage({ revision: state.revision });
    return state.revision;
  }

  return {
    mode: "demo",
    async getState() {
      state = load();
      return present(state);
    },
    async createRelease(input) {
      state = load();
      const draft = structuredClone(state);
      const release = createRelease(input);
      draft.releases.unshift(release);
      draft.revision += 1;
      draft.activity.unshift(activityEntry({
        revision: draft.revision,
        releaseId: release.id,
        releaseName: release.name,
        actor: input.actor,
        action: "release.created",
        summary: `Created ${release.name} ${release.version} for ${release.site}`,
      }));
      const revision = save(draft);
      notify();
      return { release: withReadiness(release), revision };
    },
    async recordCheck(releaseId, checkId, input) {
      state = load();
      const draft = structuredClone(state);
      const index = findRelease(draft, releaseId);
      const release = recordCheck(draft.releases[index], checkId, input);
      draft.releases[index] = release;
      draft.revision += 1;
      draft.activity.unshift(activityEntry({
        revision: draft.revision,
        releaseId: release.id,
        releaseName: release.name,
        actor: input.actor,
        action: input.complete ? "check.completed" : "check.reopened",
        summary: `${input.complete ? "Completed" : "Cleared"} ${labelFor(checkId)}`,
        note: release.checks.find((check) => check.id === checkId).evidence,
      }));
      const revision = save(draft);
      notify();
      return { release: withReadiness(release), revision };
    },
    async transition(releaseId, input) {
      state = load();
      const draft = structuredClone(state);
      const index = findRelease(draft, releaseId);
      const previous = draft.releases[index];
      const release = transitionStatus(previous, input);
      draft.releases[index] = release;
      draft.revision += 1;
      draft.activity.unshift(activityEntry({
        revision: draft.revision,
        releaseId: release.id,
        releaseName: release.name,
        actor: input.actor,
        action: "status.changed",
        summary: `${statusText(previous.status)} → ${statusText(release.status)}`,
        note: release.handoff,
      }));
      const revision = save(draft);
      notify();
      return { release: withReadiness(release), revision };
    },
    async getExport() {
      return load();
    },
    async reset() {
      const revision = save(seedState());
      notify();
      return revision;
    },
    subscribe({ onChange }) {
      listeners.add(onChange);
      return () => listeners.delete(onChange);
    },
    close() {
      channel?.removeEventListener("message", onChannel);
      channel?.close();
      globalThis.removeEventListener("storage", onStorage);
      listeners.clear();
    },
  };
}

function load() {
  const stored = localStorage.getItem(STORAGE_KEY);
  if (!stored) {
    const seeded = seedState();
    localStorage.setItem(STORAGE_KEY, JSON.stringify(seeded));
    return seeded;
  }
  try {
    const state = JSON.parse(stored);
    validateState(state);
    return state;
  } catch {
    // Demo data is disposable. A clean seed is safer than rendering corrupt state.
    const seeded = seedState();
    localStorage.setItem(STORAGE_KEY, JSON.stringify(seeded));
    return seeded;
  }
}

function seedState() {
  const state = initialState();
  const ridge = makeSeedRelease({
    id: "demo-ridge-482",
    name: "Relay firmware",
    site: "North Ridge Relay",
    version: "4.8.2",
    owner: "Mara Ellis",
    createdAt: "2026-11-28T08:15:00.000Z",
    evidence: [
      "USB-RIDGE-04 staged in the weatherproof kit; package release-4.8.2.tar.zst.",
      "SHA-256 7f2c…91ad matches signed manifest relay-4.8.2.sha256.",
      "Controller snapshot ridge-pre-482 verified on removable media.",
      "Mara confirmed telemetry ingress and store-and-forward recovery on bench unit 2.",
      "Theo Grant owns rollback; satellite voice check completed at 09:15Z.",
    ],
    target: "ready",
    actor: "Mara Ellis",
    note: "Deploy during the 14:00Z weather window. Theo remains on rollback until two clean telemetry cycles.",
  });
  const clinic = makeSeedRelease({
    id: "demo-clinic-219",
    name: "Records sync",
    site: "Juniper Field Clinic",
    version: "2.19.0",
    owner: "Sana Okafor",
    createdAt: "2026-11-26T11:20:00.000Z",
    evidence: [
      "Offline bundle records-2.19.0.rbp staged on clinic-encrypted disk A.",
      "Manifest signature and SHA-256 18b0…c442 verified by Sana.",
      "Database backup juniper-20261126-1045 restored successfully on spare node.",
      "Intake, search, and delayed sync tested with synthetic patient records only.",
      "Rollback owner Sana Okafor; paper intake fallback reviewed with shift lead.",
    ],
    target: "deployed",
    actor: "Sana Okafor",
    note: "Deployment accepted at 16:30Z. Monitor the outbound queue and retain backup for 72 hours.",
  });
  const harbor = makeSeedRelease({
    id: "demo-harbor-110",
    name: "Power controller",
    site: "Greyhaven Dock",
    version: "1.10.3",
    owner: "Inez Park",
    createdAt: "2026-11-30T06:45:00.000Z",
    evidence: [
      "Package power-1.10.3.img staged on dock maintenance laptop and SD card 7.",
      "SHA-256 a03d…7e11 verified against the signed operations manifest.",
      "Configuration export greyhaven-pre-1103 restored to a spare controller and witnessed by Inez.",
      "",
      "",
    ],
    target: "draft",
    actor: "Inez Park",
    note: "",
  });
  state.releases.push(harbor.release, ridge.release, clinic.release);
  state.activity.push(...ridge.activity, ...harbor.activity, ...clinic.activity);
  // Assign board-wide revisions in chronological order, with a deterministic
  // tie-breaker, then display the newest activity first like the server.
  state.activity.sort((a, b) => a.at.localeCompare(b.at) || a.id.localeCompare(b.id));
  state.activity.forEach((entry, index) => { entry.revision = index + 1; });
  state.revision = state.activity.length;
  state.activity.reverse();
  return validateState(state);
}

function makeSeedRelease(specification) {
  let release = createRelease(specification, { id: specification.id, now: specification.createdAt });
  const activity = [activityEntry({
    revision: 1,
    releaseId: release.id,
    releaseName: release.name,
    actor: specification.actor,
    action: "release.created",
    summary: `Created ${release.name} ${release.version} for ${release.site}`,
  }, { id: `${specification.id}-created`, now: specification.createdAt })];
  specification.evidence.forEach((evidence, index) => {
    if (!evidence) return;
    const definition = CHECK_DEFINITIONS[index];
    const at = addMinutes(specification.createdAt, (index + 1) * 12);
    release = recordCheck(release, definition.id, {
      complete: true,
      evidence,
      actor: specification.actor,
      expectedRevision: release.revision,
    }, { now: at });
    activity.push(activityEntry({
      revision: 1,
      releaseId: release.id,
      releaseName: release.name,
      actor: specification.actor,
      action: "check.completed",
      summary: `Completed ${definition.label}`,
      note: evidence,
    }, { id: `${specification.id}-${definition.id}`, now: at }));
  });
  if (specification.target !== "draft") {
    const at = addMinutes(specification.createdAt, 90);
    const previous = release.status;
    release = transitionStatus(release, {
      status: "ready",
      actor: specification.actor,
      note: specification.target === "ready" ? specification.note : "Readiness reviewed and accepted for deployment.",
      expectedRevision: release.revision,
    }, { now: at });
    activity.push(activityEntry({
      revision: 1,
      releaseId: release.id,
      releaseName: release.name,
      actor: specification.actor,
      action: "status.changed",
      summary: `${statusText(previous)} → Ready`,
      note: release.handoff,
    }, { id: `${specification.id}-ready`, now: at }));
  }
  if (specification.target === "deployed") {
    const at = addMinutes(specification.createdAt, 310);
    release = transitionStatus(release, {
      status: "deployed",
      actor: specification.actor,
      note: specification.note,
      expectedRevision: release.revision,
    }, { now: at });
    activity.push(activityEntry({
      revision: 1,
      releaseId: release.id,
      releaseName: release.name,
      actor: specification.actor,
      action: "status.changed",
      summary: "Ready → Deployed",
      note: release.handoff,
    }, { id: `${specification.id}-deployed`, now: at }));
  }
  return { release, activity };
}

function present(state) {
  return {
    ...structuredClone(state),
    releases: state.releases.map(withReadiness),
    checkDefinitions: CHECK_DEFINITIONS,
    statuses: STATUSES,
    serverTime: new Date().toISOString(),
  };
}

function withReadiness(release) {
  const copy = structuredClone(release);
  return { ...copy, readiness: readiness(copy) };
}

function findRelease(state, id) {
  const index = state.releases.findIndex((release) => release.id === id);
  if (index === -1) throw new Error("This demo release no longer exists. Reset the demo to restore seed data.");
  return index;
}

function labelFor(id) {
  return CHECK_DEFINITIONS.find((check) => check.id === id)?.label || id;
}

function statusText(id) {
  return STATUSES.find((status) => status.id === id)?.label || id;
}

function addMinutes(timestamp, minutes) {
  return new Date(Date.parse(timestamp) + minutes * 60_000).toISOString();
}
