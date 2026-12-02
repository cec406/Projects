"use strict";

const state = { entries: [], total: 0, selected: null, offset: 0, loading: false };
const $ = (id) => document.getElementById(id);
const pageSize = 50;
let noticeTimer;

function eventID() {
  if (typeof crypto.randomUUID === "function") return `web-${crypto.randomUUID()}`;
  const bytes = new Uint8Array(16);
  crypto.getRandomValues(bytes);
  return `web-${Array.from(bytes, (value) => value.toString(16).padStart(2, "0")).join("")}`;
}

function localDateTime(date = new Date()) {
  const local = new Date(date.getTime() - date.getTimezoneOffset() * 60000);
  return local.toISOString().slice(0, 19);
}

function setConnection(online, label) {
  const element = $("connection");
  element.classList.toggle("online", online);
  element.classList.toggle("offline", !online);
  element.lastElementChild.textContent = label || (online ? "Local node online" : "Local node unavailable");
}

function notify(message, isError = false) {
  clearTimeout(noticeTimer);
  const notice = $("notice");
  notice.textContent = message;
  notice.classList.toggle("error", isError);
  notice.hidden = false;
  noticeTimer = setTimeout(() => { notice.hidden = true; }, isError ? 7000 : 3500);
}

async function request(path, options = {}) {
  let response;
  try {
    response = await fetch(path, { ...options, headers: { "Accept": "application/json", ...(options.headers || {}) } });
  } catch (error) {
    setConnection(false);
    throw new Error("The local journal is unavailable. Your entry ID has been retained; retry when the node returns.");
  }
  setConnection(true);
  const payload = await response.json().catch(() => ({}));
  if (!response.ok) {
    const message = payload.error && payload.error.message ? payload.error.message : `Request failed (${response.status})`;
    throw new Error(message);
  }
  return payload;
}

function formatDate(value) {
  const date = new Date(value);
  if (Number.isNaN(date.getTime())) return value;
  return new Intl.DateTimeFormat(undefined, { dateStyle: "medium", timeStyle: "short" }).format(date);
}

function appendText(parent, tag, className, text) {
  const element = document.createElement(tag);
  if (className) element.className = className;
  element.textContent = text;
  parent.appendChild(element);
  return element;
}

function renderEntries(append = false) {
  const list = $("entry-list");
  list.setAttribute("aria-busy", "false");
  if (!append) list.replaceChildren();
  if (state.entries.length === 0) {
    const empty = document.createElement("div");
    empty.className = "empty-list";
    appendText(empty, "strong", "", "No entries in this view");
    appendText(empty, "span", "", "Adjust the filters or append the first field observation.");
    list.appendChild(empty);
  } else {
    const existing = new Set(Array.from(list.querySelectorAll(".entry-card"), (card) => card.dataset.id));
    for (const entry of state.entries) {
      if (append && existing.has(entry.client_event_id)) continue;
      const button = document.createElement("button");
      button.type = "button";
      button.className = `entry-card${state.selected && state.selected.client_event_id === entry.client_event_id ? " selected" : ""}`;
      button.dataset.id = entry.client_event_id;
      button.setAttribute("aria-label", `${entry.summary}, ${entry.status}, ${entry.site}`);
      const observed = new Date(entry.timestamp);
      const date = appendText(button, "span", "entry-date", "");
      appendText(date, "strong", "", new Intl.DateTimeFormat(undefined, { month: "short", day: "2-digit" }).format(observed));
      appendText(date, "span", "", new Intl.DateTimeFormat(undefined, { hour: "2-digit", minute: "2-digit" }).format(observed));
      const body = appendText(button, "span", "entry-body", "");
      const tags = appendText(body, "span", "entry-tags", "");
      appendText(tags, "span", "category-tag", entry.category);
      appendText(tags, "span", "entry-site", entry.site);
      appendText(body, "strong", "entry-summary", entry.summary);
      appendText(body, "span", "entry-author", `Recorded by ${entry.author}`);
      appendText(button, "span", `status-badge ${entry.status}`, entry.status);
      button.addEventListener("click", () => selectEntry(entry.client_event_id));
      list.appendChild(button);
    }
  }
  $("result-count").textContent = `${state.total} ${state.total === 1 ? "entry" : "entries"}`;
  $("load-more").hidden = state.entries.length >= state.total;
}

function queryString(offset) {
  const params = new URLSearchParams({ limit: String(pageSize), offset: String(offset) });
  for (const key of ["q", "status", "category"]) {
    const value = new FormData($("filters")).get(key);
    if (value) params.set(key, value);
  }
  return params.toString();
}

async function loadEntries(append = false) {
  if (state.loading) return;
  state.loading = true;
  $("refresh").disabled = true;
  $("load-more").disabled = true;
  if (!append) $("entry-list").setAttribute("aria-busy", "true");
  try {
    const offset = append ? state.entries.length : 0;
    const result = await request(`/api/v1/entries?${queryString(offset)}`);
    state.entries = append ? state.entries.concat(result.entries) : result.entries;
    state.total = result.total;
    state.offset = offset;
    renderEntries(append);
    if (state.selected) {
      const fresh = state.entries.find((entry) => entry.client_event_id === state.selected.client_event_id);
      if (fresh) state.selected = fresh;
      renderDetail();
    }
  } catch (error) {
    if (!append) {
      const list = $("entry-list");
      list.replaceChildren();
      list.setAttribute("aria-busy", "false");
      const empty = appendText(list, "div", "empty-list error-list", "");
      appendText(empty, "strong", "", "Journal unavailable");
      appendText(empty, "span", "", error.message);
    }
    notify(error.message, true);
  } finally {
    state.loading = false;
    $("refresh").disabled = false;
    $("load-more").disabled = false;
  }
}

async function loadHealth() {
  try {
    const health = await request("/healthz");
    $("metric-total").textContent = health.journal.entries;
    $("metric-open").textContent = health.journal.open;
    $("metric-resolved").textContent = health.journal.resolved;
    $("metric-last").textContent = health.journal.last_event ? formatDate(health.journal.last_event) : "No events yet";
  } catch (error) {
    for (const id of ["metric-total", "metric-open", "metric-resolved", "metric-last"]) $(id).textContent = "—";
  }
}

function selectEntry(id) {
  state.selected = state.entries.find((entry) => entry.client_event_id === id) || null;
  for (const card of document.querySelectorAll(".entry-card")) {
    card.classList.toggle("selected", card.dataset.id === id);
  }
  renderDetail();
  if (window.matchMedia("(max-width: 800px)").matches) $("detail-title").scrollIntoView({ behavior: "smooth", block: "start" });
}

function renderDetail() {
  const entry = state.selected;
  $("detail-empty").hidden = Boolean(entry);
  $("detail-content").hidden = !entry;
  $("detail-status").hidden = !entry;
  if (!entry) return;
  $("detail-status").className = `status-badge ${entry.status}`;
  $("detail-status").textContent = entry.status;
  $("detail-category").textContent = entry.category;
  $("detail-summary").textContent = entry.summary;
  $("detail-details").textContent = entry.details || "No additional details recorded.";
  $("detail-site").textContent = entry.site;
  $("detail-author").textContent = entry.author;
  $("detail-time").textContent = formatDate(entry.timestamp);
  $("detail-id").textContent = entry.client_event_id;
  $("resolved-row").hidden = !entry.resolved_at;
  $("detail-resolved").textContent = entry.resolved_at ? formatDate(entry.resolved_at) : "";
  $("resolve-entry").hidden = entry.status === "resolved";
}

async function resolveSelected() {
  if (!state.selected || state.selected.status === "resolved") return;
  const button = $("resolve-entry");
  button.disabled = true;
  try {
    const result = await request(`/api/v1/entries/${encodeURIComponent(state.selected.client_event_id)}/resolve`, {
      method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify({ resolved_at: new Date().toISOString() })
    });
    state.selected = result.entry;
    const index = state.entries.findIndex((entry) => entry.client_event_id === result.entry.client_event_id);
    if (index >= 0) state.entries[index] = result.entry;
    renderDetail();
    renderEntries();
    notify("Entry resolved and durably appended.");
    await loadHealth();
  } catch (error) {
    notify(error.message, true);
  } finally {
    button.disabled = false;
  }
}

async function saveEntry(event) {
  event.preventDefault();
  const form = $("entry-form");
  if (!form.reportValidity()) return;
  const save = $("save-entry");
  save.disabled = true;
  save.textContent = "Appending…";
  const data = new FormData(form);
  const observed = new Date(data.get("timestamp"));
  const payload = {
    client_event_id: data.get("client_event_id"), timestamp: observed.toISOString(),
    site: data.get("site"), author: data.get("author"), category: data.get("category"),
    summary: data.get("summary"), details: data.get("details")
  };
  try {
    const result = await request("/api/v1/entries", {
      method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify(payload)
    });
    notify(result.created ? "Field entry appended and synced." : "This event was already recorded; no duplicate created.");
    $("entry-summary").value = "";
    $("entry-details").value = "";
    $("entry-id").value = eventID();
    $("entry-time").value = localDateTime();
    state.selected = result.entry;
    await Promise.all([loadEntries(), loadHealth()]);
    renderDetail();
  } catch (error) {
    notify(`${error.message} Review and retry with the same event ID.`, true);
  } finally {
    save.disabled = false;
    save.textContent = "Append to journal →";
  }
}

$("filters").addEventListener("submit", (event) => { event.preventDefault(); loadEntries(); });
$("refresh").addEventListener("click", () => { Promise.all([loadEntries(), loadHealth()]); });
$("load-more").addEventListener("click", () => loadEntries(true));
$("resolve-entry").addEventListener("click", resolveSelected);
$("entry-form").addEventListener("submit", saveEntry);
$("entry-id").value = eventID();
$("entry-time").value = localDateTime();
Promise.allSettled([loadEntries(), loadHealth()]);
