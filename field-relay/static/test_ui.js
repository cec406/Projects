"use strict";

// Standalone fixture tests. No server, packages, or network are used.
const test = require("node:test");
const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const vm = require("node:vm");

class Element {
  constructor(tag = "div") {
    this.tagName = tag;
    this.children = [];
    this.listeners = {};
    this.attributes = {};
    this.style = {};
    this.classList = { toggle() {} };
    this.value = "";
    this.textContent = "";
    this.disabled = false;
  }
  setAttribute(name, value) { this.attributes[name] = String(value); }
  appendChild(child) { this.children.push(child); return child; }
  replaceChildren(...children) { this.children = children; }
  addEventListener(name, fn) { this.listeners[name] = fn; }
  dispatch(name) { this.listeners[name]?.({ preventDefault() {} }); }
  focus() {}
}

function setup(fetchImpl = () => { throw new Error("Unexpected network request"); }) {
  const elements = new Map();
  const document = {
    getElementById(id) {
      if (!elements.has(id)) elements.set(id, new Element());
      return elements.get(id);
    },
    createElement: (tag) => new Element(tag),
    createElementNS: (_ns, tag) => new Element(tag),
    createTextNode: (text) => { const e = new Element("#text"); e.textContent = text; return e; }
  };
  const context = {
    document, fetch: fetchImpl, AbortController,
    window: { setInterval: () => 1, clearInterval() {} }
  };
  // Expose functions only in this isolated test VM, not in the served script.
  const source = fs.readFileSync(path.join(__dirname, "app.js"), "utf8");
  const instrumented = source.replace(/\}\)\(\);\s*$/, `
    globalThis.hooks = { state, normalizeAssets, normalizeObservations, buildTracks,
      timestampOrder, compareTimestamps, fetchTelemetry };
  })();`);
  assert.notEqual(source, instrumented);
  vm.runInNewContext(instrumented, context, { filename: "app.js" });
  return { hooks: context.hooks, elements };
}

function obs(id, observed, received, data, extra = {}) {
  return {
    event_id: id, asset_id: "unit", kind: "position", sequence: 1,
    observed_at: observed, received_at: received, data, ...extra
  };
}
function summary(id, observed, received, data, extra = {}) {
  return {
    asset_id: "unit", last_event_id: id, last_observed_at: observed,
    last_received_at: received, event_count: 2, kind: "position", data, ...extra
  };
}
const at = (fraction) => `2026-01-01T00:00:00.${fraction}Z`;
const received = "2026-01-01T00:01:00.000Z";

test("asset lag uses only matching event timestamps; missing match is unknown", () => {
  const { hooks: h } = setup();
  const observations = h.normalizeObservations({ observations: [
    obs("latest", at("000"), "2026-01-01T00:00:03Z", { lat: 1, lon: 2 }),
    obs("old", at("000"), received, { lat: 3, lon: 4 })
  ] });
  const a = h.normalizeAssets({ assets: [summary("latest", at("000"), received, { lat: 1, lon: 2 })] }, observations)[0];
  assert.equal(a.lagMs, 3000);
  const absent = h.normalizeAssets({ assets: [summary("absent", at("000"), received, { lat: 1, lon: 2 })] }, observations)[0];
  assert.equal(absent.lagMs, null);
  const wrongAsset = h.normalizeAssets({ assets: [summary("latest", at("000"), received, {}, { asset_id: "other" })] }, observations)[0];
  assert.equal(wrongAsset.lagMs, null);
});

test("paired lag preserves microseconds and timestamps sort at hub precision", () => {
  const { hooks: h } = setup();
  const events = h.normalizeObservations({ observations: [
    obs("e", at("123456"), at("123999"), { lat: 1, lon: 2 })
  ] });
  assert.equal(events[0].lagMs, 0.543);
  assert.equal(h.compareTimestamps(h.timestampOrder(at("1234569")), h.timestampOrder(at("1234561"))), 0);
  assert.ok(h.compareTimestamps(h.timestampOrder(at("123457")), h.timestampOrder(at("123456"))) > 0);
  assert.equal(h.compareTimestamps(h.timestampOrder("2026-01-01T01:00:00.123456+01:00"), h.timestampOrder(at("123456"))), 0);
});

test("position summary outside recent window wins by sub-millisecond observed time", () => {
  const { hooks: h } = setup();
  h.state.observations = h.normalizeObservations({ observations: [
    obs("window", at("123456"), received, { lat: 1, lon: 2 }, { sequence: 999 })
  ] });
  h.state.assets = h.normalizeAssets({ assets: [
    summary("summary", at("123457"), received, { lat: 3, lon: 4 }, { sequence: 1 })
  ] }, h.state.observations);
  const track = h.buildTracks().tracks[0];
  assert.equal(track.points.length, 2);
  assert.equal(track.latest.eventId, "summary");
  assert.equal(track.latest.x, 4);
  assert.equal(track.latest.lagMs, null);
});

test("deduplicates by event ID and uses hub receipt order for exact observed-time ties, not sequence", () => {
  const { hooks: h } = setup();
  h.state.observations = h.normalizeObservations({ observations: [
    obs("new-receipt", at("123456"), received, { x: 10, y: 20 }, { sequence: 1 }),
    obs("old-receipt", at("123456"), received, { x: 30, y: 40 }, { sequence: 999 })
  ] });
  h.state.assets = h.normalizeAssets({ assets: [
    summary("new-receipt", at("123456"), received, { x: 10, y: 20 })
  ] }, h.state.observations);
  let track = h.buildTracks().tracks[0];
  assert.equal(track.points.length, 2);
  assert.equal(track.latest.eventId, "new-receipt");
  h.state.assets = h.normalizeAssets({ assets: [
    summary("outside-window", at("123456"), received, { x: 50, y: 60 })
  ] }, h.state.observations);
  track = h.buildTracks().tracks[0];
  assert.equal(track.latest.eventId, "new-receipt");
});

test("only valid position kinds plot; invalid geo never falls through to local", () => {
  const { hooks: h } = setup();
  const observations = h.normalizeObservations({ observations: [
    obs("bad-lat", at("1"), received, { lat: 91, lon: 1, x: 7, y: 8 }),
    obs("bad-lon", at("2"), received, { lat: 1, lon: -181 }),
    obs("not-position", at("3"), received, { lat: 1, lon: 2 }, { kind: "status" }),
    obs("boundary", at("4"), received, { lat: -90, lon: 180 })
  ] });
  assert.equal(observations[0].position, null);
  assert.equal(observations[1].position, null);
  assert.equal(observations[2].position, null);
  assert.equal(observations[3].position.x, 180);
  h.state.observations = observations;
  h.state.assets = h.normalizeAssets({ assets: [summary("status", at("5"), received, { x: 1, y: 2 }, { kind: "status" })] }, observations);
  assert.equal(h.state.assets[0].position, null);
  const result = h.buildTracks();
  assert.equal(result.tracks[0].points.length, 1);
  assert.equal(result.tracks[0].latest.eventId, "boundary");
});

test("mixed coordinate modes never present an older fix as latest", () => {
  const { hooks: h } = setup();
  h.state.observations = h.normalizeObservations({ observations: [
    obs("old", at("1"), received, { lat: 1, lon: 2 })
  ] });
  h.state.assets = h.normalizeAssets({ assets: [summary("new", at("2"), received, { x: 10, y: 20 })] }, h.state.observations);
  const result = h.buildTracks();
  assert.equal(result.mode, "LOCAL");
  assert.equal(result.tracks[0].latest.eventId, "new");
});

test("clear and token edits abort and invalidate pending requests, restoring controls", async () => {
  const requests = [];
  const { hooks: h, elements } = setup((url, options) => new Promise((resolve) => {
    // Deliberately ignore abort: seq validation must still block stale responses.
    requests.push({ url, options, resolve });
  }));
  const input = elements.get("token-input");
  const button = elements.get("refresh-btn");
  const payload = { assets: [summary("e", at("1"), received, { lat: 1, lon: 2 })] };
  const response = (body) => ({ ok: true, json: async () => body });

  input.value = "first";
  input.dispatch("input");
  let pending = h.fetchTelemetry();
  assert.equal(button.disabled, true);
  elements.get("clear-token-btn").dispatch("click");
  assert.equal(requests[0].options.signal.aborted, true);
  assert.equal(requests[1].options.signal.aborted, true);
  assert.equal(button.disabled, false);
  assert.equal(h.state.inFlight, false);
  requests[0].resolve(response(payload));
  requests[1].resolve(response({ observations: [] }));
  await pending;
  assert.equal(h.state.assets.length, 0);
  assert.equal(input.value, "");

  input.value = "first";
  input.dispatch("input");
  pending = h.fetchTelemetry();
  input.value = "second";
  input.dispatch("input");
  assert.equal(requests[2].options.signal.aborted, true);
  assert.equal(button.disabled, false);
  const fresh = h.fetchTelemetry();
  assert.equal(button.disabled, true);
  requests[2].resolve(response(payload));
  requests[3].resolve(response({ observations: [] }));
  await pending;
  assert.equal(button.disabled, true, "stale finally must not reset a newer request");
  assert.equal(h.state.assets.length, 0);
  requests[4].resolve(response(payload));
  requests[5].resolve(response({ observations: [] }));
  await fresh;
  assert.equal(button.disabled, false);
  assert.equal(h.state.assets.length, 1);
  assert.equal(h.state.token, "second");
  assert.equal(requests[4].options.headers.Authorization, "Bearer second");
});

test("401 and 403 pause auto polling and report clear errors", async () => {
  for (const status of [401, 403]) {
    const { hooks: h, elements } = setup(async () => ({ ok: false, status }));
    elements.get("token-input").value = "secret";
    elements.get("token-input").dispatch("input");
    h.state.autoPoll = true;
    await h.fetchTelemetry();
    assert.equal(h.state.autoPoll, false);
    assert.match(elements.get("alert-text").textContent, new RegExp(String(status)));
    assert.equal(elements.get("refresh-btn").disabled, false);
  }
});
