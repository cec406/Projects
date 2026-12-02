import { open, readFile, rename, mkdir, unlink } from "node:fs/promises";
import path from "node:path";
import {
  DomainError,
  MAX_ACTIVITY,
  activityEntry,
  createRelease,
  filterReleases,
  initialState,
  readiness,
  recordCheck,
  statusLabel,
  transitionStatus,
  validateState,
} from "../shared/domain.js";

export class ReleaseStore {
  #file;
  #state;
  #queue = Promise.resolve();
  #listeners = new Set();
  #persistenceOptions;

  constructor(file, state, persistenceOptions) {
    this.#file = path.resolve(file);
    this.#state = state;
    this.#persistenceOptions = persistenceOptions;
  }

  static async open(file, { syncDirectory = syncDirectoryDefault, onDurabilityWarning = defaultDurabilityWarning } = {}) {
    const persistenceOptions = { syncDirectory, onDurabilityWarning };
    const absolute = path.resolve(file);
    await mkdir(path.dirname(absolute), { recursive: true });
    let state;
    try {
      const source = await readFile(absolute, "utf8");
      try {
        state = JSON.parse(source);
      } catch (error) {
        throw new Error(`Cannot parse data file ${absolute}: ${error.message}`, { cause: error });
      }
      validateState(state);
    } catch (error) {
      if (error.code !== "ENOENT") throw error;
      state = initialState();
      const warning = await writeAtomic(absolute, state, persistenceOptions);
      if (warning) reportDurabilityWarning(onDurabilityWarning, warning.error, absolute);
    }
    return new ReleaseStore(absolute, state, persistenceOptions);
  }

  get file() {
    return this.#file;
  }

  snapshot() {
    const state = structuredClone(this.#state);
    state.releases = state.releases.map(withReadiness);
    return state;
  }

  exportState() {
    return structuredClone(this.#state);
  }

  list(filters = {}) {
    return filterReleases(this.#state.releases, filters).map((release) => withReadiness(structuredClone(release)));
  }

  get(id) {
    const release = this.#state.releases.find((candidate) => candidate.id === id);
    if (!release) throw notFound(id);
    return withReadiness(structuredClone(release));
  }

  subscribe(listener) {
    this.#listeners.add(listener);
    return () => this.#listeners.delete(listener);
  }

  async create(input) {
    return this.#commit((draft, revision) => {
      const release = createRelease(input);
      draft.releases.unshift(release);
      const actor = cleanActor(input.actor);
      draft.activity.unshift(activityEntry({
        revision,
        releaseId: release.id,
        releaseName: release.name,
        actor,
        action: "release.created",
        summary: `Created ${release.name} ${release.version} for ${release.site}`,
      }));
      return {
        result: { release: withReadiness(release) },
        event: { releaseId: release.id, action: "release.created" },
      };
    });
  }

  async recordCheck(id, checkId, input) {
    return this.#commit((draft, revision) => {
      const index = findIndex(draft, id);
      const previous = draft.releases[index];
      const release = recordCheck(previous, checkId, input);
      draft.releases[index] = release;
      const definition = release.checks.find((check) => check.id === checkId);
      const label = checkId.split("-").map(capitalize).join(" ");
      const actor = cleanActor(input.actor);
      draft.activity.unshift(activityEntry({
        revision,
        releaseId: release.id,
        releaseName: release.name,
        actor,
        action: input.complete ? "check.completed" : "check.reopened",
        summary: `${input.complete ? "Completed" : "Cleared"} ${label}`,
        note: definition.evidence,
      }));
      return {
        result: { release: withReadiness(release) },
        event: { releaseId: release.id, action: input.complete ? "check.completed" : "check.reopened" },
      };
    });
  }

  async transition(id, input) {
    return this.#commit((draft, revision) => {
      const index = findIndex(draft, id);
      const previous = draft.releases[index];
      const release = transitionStatus(previous, input);
      draft.releases[index] = release;
      const actor = cleanActor(input.actor);
      draft.activity.unshift(activityEntry({
        revision,
        releaseId: release.id,
        releaseName: release.name,
        actor,
        action: "status.changed",
        summary: `${statusLabel(previous.status)} → ${statusLabel(release.status)}`,
        note: release.handoff,
      }));
      return {
        result: { release: withReadiness(release) },
        event: { releaseId: release.id, action: "status.changed" },
      };
    });
  }

  async idle() {
    await this.#queue;
  }

  #commit(operation) {
    const run = this.#queue.then(async () => {
      const draft = structuredClone(this.#state);
      const revision = draft.revision + 1;
      const { result, event } = operation(draft, revision);
      draft.revision = revision;
      if (draft.activity.length > MAX_ACTIVITY) draft.activity.length = MAX_ACTIVITY;
      validateState(draft);
      const warning = await writeAtomic(this.#file, draft, this.#persistenceOptions);
      this.#state = draft;
      if (warning) reportDurabilityWarning(this.#persistenceOptions.onDurabilityWarning, warning.error, this.#file);
      const message = { revision, ...event };
      for (const listener of this.#listeners) {
        try {
          listener(message);
        } catch {
          // A disconnected SSE client must not interrupt persistence or other clients.
        }
      }
      return { ...structuredClone(result), revision };
    });
    this.#queue = run.catch(() => {});
    return run;
  }
}

export async function writeAtomic(file, state, { syncDirectory = syncDirectoryDefault } = {}) {
  const directory = path.dirname(file);
  await mkdir(directory, { recursive: true });
  const temporary = path.join(
    directory,
    `.${path.basename(file)}.${process.pid}.${globalThis.crypto.randomUUID()}.tmp`,
  );
  let handle;
  try {
    handle = await open(temporary, "wx", 0o600);
    await handle.writeFile(`${JSON.stringify(state, null, 2)}\n`, "utf8");
    await handle.sync();
    await handle.close();
    handle = undefined;
    await rename(temporary, file);
  } catch (error) {
    if (handle) await handle.close().catch(() => {});
    await unlink(temporary).catch(() => {});
    throw error;
  }

  // Rename is the commit point. A later directory sync error cannot roll it
  // back: return a warning so the caller publishes the committed state.
  try {
    await syncDirectory(directory);
    return null;
  } catch (error) {
    return { error };
  }
}

async function syncDirectoryDefault(directory) {
  const handle = await open(directory, "r");
  try {
    await handle.sync();
  } finally {
    await handle.close();
  }
}

function defaultDurabilityWarning(error, file) {
  console.warn(`Release Board: committed ${file}, but directory sync failed; crash durability is uncertain:`, error);
}

function reportDurabilityWarning(handler, error, file) {
  try {
    handler(error, file);
  } catch (reportError) {
    // A broken warning handler cannot turn a committed rename into a failure.
    try { console.warn("Release Board: durability warning handler failed:", reportError); } catch { /* best effort */ }
  }
}

function withReadiness(release) {
  return { ...release, readiness: readiness(release) };
}

function findIndex(state, id) {
  const index = state.releases.findIndex((release) => release.id === id);
  if (index === -1) throw notFound(id);
  return index;
}

function notFound(id) {
  return new DomainError("RELEASE_NOT_FOUND", `Release ${id} was not found.`, { status: 404 });
}

function cleanActor(actor) {
  return typeof actor === "string" && actor.trim() ? actor.trim() : "Unknown operator";
}

function capitalize(word) {
  return `${word.charAt(0).toUpperCase()}${word.slice(1)}`;
}
