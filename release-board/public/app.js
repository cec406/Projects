import { allowedTransitions, filterReleases, statusLabel } from "./shared/domain.js";

const demoMode = new URLSearchParams(location.search).get("demo") === "1"
  || location.pathname === "/release-board" || location.pathname.startsWith("/release-board/");
const client = demoMode
  ? (await import("./demo.js")).createDemoClient()
  : (await import("./api.js")).createApiClient();

const elements = {
  list: document.querySelector("#release-list"),
  detail: document.querySelector("#release-detail"),
  search: document.querySelector("#release-search"),
  status: document.querySelector("#status-filter"),
  site: document.querySelector("#site-filter"),
  count: document.querySelector("#result-count"),
  dialog: document.querySelector("#release-dialog"),
  createForm: document.querySelector("#create-form"),
  operator: document.querySelector("#operator-name"),
  connection: document.querySelector("#connection-status"),
  connectionLabel: document.querySelector("#connection-label"),
  demoBanner: document.querySelector("#demo-banner"),
  resetDemo: document.querySelector("#reset-demo"),
  toast: document.querySelector("#toast"),
};

let state = { revision: 0, releases: [], activity: [], checkDefinitions: [], statuses: [] };
let selectedId = null;
let loadGeneration = 0;
let toastTimer;
let pending = false;
const relativeFormatter = new Intl.RelativeTimeFormat(undefined, { numeric: "auto" });

elements.operator.value = readPreference("release-board.operator");
elements.demoBanner.hidden = !demoMode;
setConnection(demoMode ? "live" : "connecting", demoMode ? "Demo · local" : "Connecting");

elements.createForm.addEventListener("submit", createRelease);
document.querySelector("#new-release").addEventListener("click", () => {
  elements.createForm.reset();
  elements.dialog.showModal();
  document.querySelector("#release-dialog input")?.focus();
});
document.querySelector("#close-dialog").addEventListener("click", () => elements.dialog.close());
document.querySelector("#cancel-create").addEventListener("click", () => elements.dialog.close());
elements.dialog.addEventListener("click", (event) => {
  if (event.target === elements.dialog) elements.dialog.close();
});
elements.operator.addEventListener("change", () => {
  writePreference("release-board.operator", elements.operator.value.trim());
});
elements.search.addEventListener("input", renderList);
elements.status.addEventListener("change", renderList);
elements.site.addEventListener("change", renderList);
document.querySelector("#export-data").addEventListener("click", exportData);
elements.resetDemo.addEventListener("click", resetDemo);
document.addEventListener("keydown", (event) => {
  if (event.key === "/" && !isTyping(event.target) && !elements.dialog.open) {
    event.preventDefault();
    elements.search.focus();
  }
});

const unsubscribe = client.subscribe({
  onOpen: () => setConnection("live", "Live updates"),
  onChange: () => void refresh({ quiet: true }),
  onError: () => setConnection("connecting", "Reconnecting"),
});
globalThis.addEventListener("pagehide", () => {
  unsubscribe();
  client.close?.();
});
await refresh();

async function refresh({ quiet = false } = {}) {
  const generation = ++loadGeneration;
  try {
    const next = await client.getState();
    if (generation !== loadGeneration) return;
    state = next;
    if (!state.releases.some((release) => release.id === selectedId)) {
      selectedId = filteredReleases()[0]?.id || state.releases[0]?.id || null;
    }
    render();
    if (!demoMode && client.mode === "server") setConnection("live", "Board connected");
  } catch (error) {
    if (!demoMode) setConnection("offline", "Server offline");
    renderError(error);
    if (!quiet) showToast(error.message, true);
  }
}

function render() {
  renderMetrics();
  renderSiteFilter();
  renderList();
  renderDetail();
}

function renderMetrics() {
  const { releases } = state;
  const sites = new Set(releases.map((release) => release.site));
  const pendingChecks = releases
    .filter((release) => release.status === "draft")
    .reduce((total, release) => total + release.readiness.requiredCount - release.readiness.completeCount, 0);
  setText("#metric-total", releases.length);
  setText("#metric-ready", releases.filter((release) => release.status === "ready").length);
  setText("#metric-draft", releases.filter((release) => release.status === "draft").length);
  setText("#metric-deployed", releases.filter((release) => release.status === "deployed").length);
  setText("#metric-sites", `${sites.size} field ${sites.size === 1 ? "site" : "sites"}`);
  setText("#metric-checks", `${pendingChecks} required ${pendingChecks === 1 ? "check" : "checks"} outstanding`);
}

function renderSiteFilter() {
  const current = elements.site.value;
  const sites = [...new Set(state.releases.map((release) => release.site))].sort((a, b) => a.localeCompare(b));
  const options = [new Option("All sites", ""), ...sites.map((site) => new Option(site, site))];
  elements.site.replaceChildren(...options);
  elements.site.value = sites.includes(current) ? current : "";
}

function renderList() {
  const releases = filteredReleases();
  elements.count.textContent = String(releases.length);
  elements.list.setAttribute("aria-busy", "false");
  if (!releases.length) {
    const empty = node("div", "empty-list");
    empty.append(
      node("span", "empty-symbol", "⌕"),
      node("h4", "", state.releases.length ? "No matching releases" : "No releases yet"),
      node("p", "", state.releases.length ? "Try clearing the search or filters." : "Create the first field readiness record."),
    );
    elements.list.replaceChildren(empty);
    renderDetail();
    return;
  }
  const cards = releases.map((release) => {
    const card = node("button", `release-card${release.id === selectedId ? " selected" : ""}`);
    card.type = "button";
    card.setAttribute("aria-pressed", String(release.id === selectedId));
    card.setAttribute("aria-label", `${release.name}, ${release.site}, ${statusLabel(release.status)}`);
    card.addEventListener("click", () => {
      selectedId = release.id;
      renderList();
      renderDetail();
      if (globalThis.matchMedia("(max-width: 900px)").matches) {
        elements.detail.scrollIntoView({ behavior: "smooth", block: "start" });
      }
    });
    const top = node("div", "release-card-top");
    top.append(node("h4", "", release.name), statusBadge(release.status));
    const site = node("p", "release-site");
    site.append(document.createTextNode(release.site), document.createTextNode("  /  "), node("span", "", release.version));
    const bottom = node("div", "release-card-bottom");
    const progress = document.createElement("progress");
    progress.max = release.readiness.requiredCount;
    progress.value = release.readiness.completeCount;
    progress.setAttribute("aria-label", `${release.readiness.completeCount} of ${release.readiness.requiredCount} checks complete`);
    bottom.append(progress, node("small", "", `${release.readiness.completeCount}/${release.readiness.requiredCount} checks`));
    card.append(top, site, bottom);
    return card;
  });
  elements.list.replaceChildren(...cards);
}

function renderDetail() {
  const release = state.releases.find((candidate) => candidate.id === selectedId);
  elements.detail.setAttribute("aria-busy", "false");
  if (!release) {
    const empty = node("div", "empty-detail");
    empty.append(
      node("span", "empty-symbol", "↗"),
      node("h3", "", state.releases.length ? "Select a field release" : "Start a readiness record"),
      node("p", "", state.releases.length ? "Choose a release to inspect its evidence and handoff." : "Use New release to create a deployment checklist."),
    );
    elements.detail.replaceChildren(empty);
    return;
  }

  const header = node("header", "detail-header");
  const headingRow = node("div", "detail-heading-row");
  const titleGroup = node("div");
  titleGroup.append(node("p", "eyebrow", `${release.site} / version ${release.version}`), node("h2", "", release.name));
  headingRow.append(titleGroup, statusBadge(release.status));
  const metadata = node("ul", "detail-meta");
  metadata.append(
    metaItem("Owner", release.owner),
    metaItem("Updated", relativeTime(release.updatedAt)),
    metaItem("Record", `r${release.revision}`),
  );
  header.append(headingRow, metadata);

  const body = node("div", "detail-body");
  body.append(renderChecklist(release), renderHandoff(release));
  elements.detail.replaceChildren(header, body);
}

function renderChecklist(release) {
  const section = node("section", "checklist-section");
  const heading = node("div", "section-heading");
  const headingText = node("div");
  headingText.append(node("p", "eyebrow", "Deployment gate"), node("h3", "", "Required readiness"));
  heading.append(headingText, node("span", "", `${release.readiness.completeCount} / ${release.readiness.requiredCount} evidenced`));
  section.append(heading);

  const blocked = !release.readiness.ready;
  const notice = node("div", `blocked-panel${blocked ? "" : " ready-panel"}`);
  if (blocked) {
    notice.append(
      node("strong", "", `${release.readiness.reasons.length} ${release.readiness.reasons.length === 1 ? "check blocks" : "checks block"} handoff`),
      node("p", "", release.readiness.reasons.slice(0, 2).join(" · ")),
    );
  } else if (release.status === "draft") {
    notice.append(node("strong", "", "Readiness gate passed"), node("p", "", "All required evidence is present. The release can be marked ready."));
  } else {
    notice.append(node("strong", "", "Evidence record locked"), node("p", "", "Reopen a ready release before changing evidence. Deployed evidence remains immutable."));
  }
  section.append(notice);

  const list = node("div", "checklist");
  for (const check of release.readiness.checks) {
    const item = node("article", `check-item${check.satisfied ? " complete" : ""}`);
    const label = node("label", "check-label");
    const checkbox = document.createElement("input");
    const inputId = `check-${release.id}-${check.id}`;
    checkbox.id = inputId;
    checkbox.type = "checkbox";
    checkbox.checked = check.complete;
    checkbox.disabled = release.status !== "draft" || pending;
    label.htmlFor = inputId;
    const labelText = node("div");
    const title = node("div", "check-title");
    title.append(node("span", "", check.label), node("small", "", check.satisfied ? "EVIDENCED" : "REQUIRED"));
    labelText.append(title, node("p", "check-description", check.description));
    label.append(checkbox, labelText);

    const form = node("form", "evidence-form");
    const evidenceId = `evidence-${release.id}-${check.id}`;
    const evidenceLabel = node("label", "", "Evidence / verification reference");
    evidenceLabel.htmlFor = evidenceId;
    const evidenceRow = node("div", "evidence-row");
    const evidence = document.createElement("textarea");
    evidence.id = evidenceId;
    evidence.value = check.evidence;
    evidence.maxLength = 2000;
    evidence.rows = 1;
    evidence.required = release.status === "draft";
    evidence.disabled = release.status !== "draft" || pending;
    evidence.placeholder = "Manifest ID, observed result, named operator…";
    evidence.setAttribute("aria-label", `${check.label} evidence`);
    const save = node("button", "button button-quiet button-small", check.complete ? "Update" : "Record");
    save.type = "submit";
    save.disabled = release.status !== "draft" || pending;
    evidenceRow.append(evidence, save);
    form.append(evidenceLabel, evidenceRow);

    const saveEvidence = async (complete) => {
      if (complete && !evidence.value.trim()) {
        checkbox.checked = false;
        evidence.focus();
        showToast("Add evidence before completing this check.", true);
        return;
      }
      await mutate(save, () => client.recordCheck(release.id, check.id, {
        complete,
        evidence: complete ? evidence.value : "",
        actor: actor(),
        expectedRevision: release.revision,
      }), complete ? `${check.label} recorded.` : `${check.label} reopened.`);
    };
    form.addEventListener("submit", (event) => {
      event.preventDefault();
      void saveEvidence(true);
    });
    checkbox.addEventListener("change", () => void saveEvidence(checkbox.checked));

    item.append(label, form);
    if (check.updatedAt) {
      item.append(node("p", "check-record", `${check.updatedBy || "Unknown operator"} · ${relativeTime(check.updatedAt)} · ${formatDate(check.updatedAt)}`));
    }
    list.append(item);
  }
  section.append(list);
  return section;
}

function renderHandoff(release) {
  const aside = node("aside", "handoff-section");
  const transitionSection = node("section");
  transitionSection.append(node("p", "eyebrow", "Operational handoff"), node("h3", "", "Status & transfer"));
  if (release.handoff) transitionSection.append(node("p", "handoff-note", release.handoff));

  const form = node("form", "handoff-form");
  const noteLabel = node("label", "", "Shift note / deployment instructions");
  const note = document.createElement("textarea");
  note.maxLength = 2000;
  note.placeholder = "Timing, monitoring, rollback contact, or acceptance criteria…";
  note.disabled = pending || !allowedTransitions(release.status).length;
  noteLabel.append(note);
  const buttons = node("div", "transition-buttons");
  const transitions = allowedTransitions(release.status);
  for (const target of transitions) {
    const blocked = ["ready", "deployed"].includes(target) && !release.readiness.ready;
    const button = node("button", `button ${target === "rolled-back" ? "button-danger" : target === "draft" ? "button-quiet" : "button-primary"}`, transitionLabel(target));
    button.type = "submit";
    button.disabled = pending || blocked;
    if (blocked) button.title = "Complete all required evidence first.";
    button.addEventListener("click", (event) => {
      event.preventDefault();
      if (["deployed", "rolled-back"].includes(target)) {
        const message = target === "deployed"
          ? `Confirm ${release.name} ${release.version} was deployed at ${release.site}?`
          : `Record a rollback for ${release.name} ${release.version}?`;
        if (!globalThis.confirm(message)) return;
      }
      void mutate(button, () => client.transition(release.id, {
        status: target,
        note: note.value,
        actor: actor(),
        expectedRevision: release.revision,
      }), `Release moved to ${statusLabel(target)}.`);
    });
    buttons.append(button);
  }
  form.append(noteLabel, buttons);
  transitionSection.append(form, node("p", "revision-note", `Optimistic revision ${release.revision} · Board revision ${state.revision}`));

  const activitySection = node("section");
  activitySection.append(node("p", "eyebrow", "Audit trail"), node("h3", "", "Activity & handoff"));
  const activities = state.activity.filter((entry) => entry.releaseId === release.id).slice(0, 8);
  if (!activities.length) {
    activitySection.append(node("p", "activity-empty", "Activity will appear here as evidence and handoffs are recorded."));
  } else {
    const list = node("ol", "activity-list");
    for (const entry of activities) {
      const item = node("li", "activity-item");
      item.append(node("p", "", entry.summary));
      const meta = node("p", "activity-meta");
      const time = node("time", "", `${entry.actor} · ${relativeTime(entry.at)}`);
      time.dateTime = entry.at;
      time.title = formatDate(entry.at);
      meta.append(time);
      item.append(meta);
      if (entry.note) item.append(node("p", "activity-evidence", entry.note));
      list.append(item);
    }
    activitySection.append(list);
  }
  aside.append(transitionSection, activitySection);
  return aside;
}

async function createRelease(event) {
  event.preventDefault();
  const submit = elements.createForm.querySelector("button[type='submit']");
  const data = new FormData(elements.createForm);
  await mutate(submit, () => client.createRelease({
    name: data.get("name"),
    site: data.get("site"),
    version: data.get("version"),
    owner: data.get("owner"),
    actor: actor(),
  }), "Release created. Add readiness evidence.", (result) => {
    selectedId = result.release.id;
    elements.dialog.close();
  });
}

async function mutate(button, operation, successMessage, after) {
  if (pending) return;
  pending = true;
  button.disabled = true;
  try {
    const result = await operation();
    after?.(result);
    pending = false;
    await refresh({ quiet: true });
    showToast(successMessage);
    return result;
  } catch (error) {
    if (error.code === "STALE_REVISION") {
      pending = false;
      await refresh({ quiet: true });
    }
    showToast(error.message || "The operation could not be saved.", true);
    button.disabled = false;
  } finally {
    pending = false;
  }
}

async function exportData() {
  const button = document.querySelector("#export-data");
  button.disabled = true;
  try {
    const data = await client.getExport();
    const blob = new Blob([`${JSON.stringify(data, null, 2)}\n`], { type: "application/json" });
    const url = URL.createObjectURL(blob);
    const link = document.createElement("a");
    link.href = url;
    link.download = `release-board-${new Date().toISOString().slice(0, 10)}.json`;
    document.body.append(link);
    link.click();
    link.remove();
    setTimeout(() => URL.revokeObjectURL(url), 1000);
    showToast("JSON export prepared.");
  } catch (error) {
    showToast(error.message, true);
  } finally {
    button.disabled = false;
  }
}

async function resetDemo() {
  if (!globalThis.confirm("Reset all browser demo releases and activity to the original synthetic data?")) return;
  try {
    await client.reset();
    selectedId = null;
    await refresh({ quiet: true });
    showToast("Demo data reset.");
  } catch (error) {
    showToast(error.message, true);
  }
}

function filteredReleases() {
  return filterReleases(state.releases, {
    query: elements.search.value,
    status: elements.status.value,
    site: elements.site.value,
  });
}

function statusBadge(status) {
  return node("span", `status-badge status-${status}`, statusLabel(status));
}

function metaItem(label, value) {
  const item = node("li");
  item.append(document.createTextNode(`${label} `), node("strong", "", value));
  return item;
}

function transitionLabel(target) {
  return {
    ready: "Mark ready for deployment",
    deployed: "Confirm deployed",
    draft: "Reopen readiness checklist",
    "rolled-back": "Record rollback",
  }[target] || `Move to ${statusLabel(target)}`;
}

function actor() {
  const value = elements.operator.value.trim();
  writePreference("release-board.operator", value);
  return value || "Unnamed operator";
}

function setConnection(kind, label) {
  elements.connection.className = `connection ${kind}`;
  elements.connectionLabel.textContent = label;
}

function renderError(error) {
  if (state.releases.length) return;
  const empty = node("div", "empty-detail");
  empty.append(
    node("span", "empty-symbol", "!"),
    node("h3", "", "Board unavailable"),
    node("p", "", error.message || "The release register could not be loaded."),
  );
  const retry = node("button", "button button-quiet", "Retry connection");
  retry.type = "button";
  retry.addEventListener("click", () => void refresh());
  empty.append(document.createElement("br"), retry);
  elements.detail.replaceChildren(empty);
  elements.list.replaceChildren();
  elements.list.setAttribute("aria-busy", "false");
}

function showToast(message, error = false) {
  clearTimeout(toastTimer);
  elements.toast.textContent = message;
  elements.toast.className = `toast${error ? " error" : ""}`;
  elements.toast.hidden = false;
  toastTimer = setTimeout(() => { elements.toast.hidden = true; }, error ? 6500 : 3500);
}

function relativeTime(timestamp) {
  const difference = Date.parse(timestamp) - Date.now();
  const absolute = Math.abs(difference);
  const [unit, divisor] = absolute < 60_000
    ? ["second", 1000]
    : absolute < 3_600_000
      ? ["minute", 60_000]
      : absolute < 86_400_000
        ? ["hour", 3_600_000]
        : ["day", 86_400_000];
  return relativeFormatter.format(Math.round(difference / divisor), unit);
}

function formatDate(timestamp) {
  return new Intl.DateTimeFormat(undefined, {
    dateStyle: "medium",
    timeStyle: "short",
  }).format(new Date(timestamp));
}

function setText(selector, value) {
  document.querySelector(selector).textContent = String(value);
}

function node(tag, className = "", text) {
  const element = document.createElement(tag);
  if (className) element.className = className;
  if (text !== undefined) element.textContent = String(text);
  return element;
}

function isTyping(target) {
  return target instanceof HTMLElement && (["INPUT", "TEXTAREA", "SELECT"].includes(target.tagName) || target.isContentEditable);
}

function readPreference(key) {
  try {
    return localStorage.getItem(key) || "";
  } catch {
    return "";
  }
}

function writePreference(key, value) {
  try {
    localStorage.setItem(key, value);
  } catch {
    // Operator preference is optional; release data errors are surfaced separately.
  }
}
