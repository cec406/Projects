"use strict";

(function () {
  const POLL_INTERVAL_MS = 5000;
  const OBS_LIMIT = 50;
  const SVG_NS = "http://www.w3.org/2000/svg";

  const TRACK_PALETTE = [
    "#10b981", // emerald
    "#38bdf8", // cyan
    "#f59e0b", // amber
    "#a78bfa", // violet
    "#2dd4bf", // teal
    "#fb923c", // orange
    "#f472b6", // rose
    "#84cc16"  // lime
  ];

  // Runtime state (token is strictly in-memory only)
  const state = {
    token: "",
    autoPoll: false,
    pollTimerId: null,
    inFlight: false,
    requestController: null,
    requestSeq: 0,
    selectedAssetId: null,
    assets: [],
    observations: [],
    lastFetchAt: null,
    assetColorMap: new Map()
  };

  // DOM references
  const dom = {
    authForm: document.getElementById("auth-form"),
    tokenInput: document.getElementById("token-input"),
    clearTokenBtn: document.getElementById("clear-token-btn"),
    refreshBtn: document.getElementById("refresh-btn"),
    pollToggleBtn: document.getElementById("poll-toggle-btn"),
    pollToggleLabel: document.getElementById("poll-toggle-label"),

    alertBar: document.getElementById("alert-bar"),
    alertText: document.getElementById("alert-text"),
    alertMeta: document.getElementById("alert-meta"),

    kpiAssets: document.getElementById("kpi-assets"),
    kpiAssetsSub: document.getElementById("kpi-assets-sub"),
    kpiObs: document.getElementById("kpi-obs"),
    kpiObsSub: document.getElementById("kpi-obs-sub"),
    kpiSync: document.getElementById("kpi-sync"),
    kpiSyncSub: document.getElementById("kpi-sync-sub"),
    kpiStatusCard: document.getElementById("kpi-status-card"),
    kpiStatus: document.getElementById("kpi-status"),
    kpiStatusSub: document.getElementById("kpi-status-sub"),

    plotModeBadge: document.getElementById("plot-mode-badge"),
    plotCountBadge: document.getElementById("plot-count-badge"),
    sectorSvg: document.getElementById("sector-svg"),
    plotReadout: document.getElementById("plot-readout"),
    plotBounds: document.getElementById("plot-bounds"),

    rosterCountBadge: document.getElementById("roster-count-badge"),
    clearFilterBtn: document.getElementById("clear-filter-btn"),
    rosterList: document.getElementById("roster-list"),

    ledgerFilterBadge: document.getElementById("ledger-filter-badge"),
    ledgerCountBadge: document.getElementById("ledger-count-badge"),
    ledgerTbody: document.getElementById("ledger-tbody")
  };

  // ---- Utilities ----

  function createEl(tag, className, text) {
    const el = document.createElement(tag);
    if (className) el.className = className;
    if (text !== undefined && text !== null) el.textContent = String(text);
    return el;
  }

  function createSvgEl(tag, attrs) {
    const el = document.createElementNS(SVG_NS, tag);
    if (attrs) {
      for (const [k, v] of Object.entries(attrs)) {
        el.setAttribute(k, String(v));
      }
    }
    return el;
  }

  function parseTimestampMs(val) {
    if (val === null || val === undefined || val === "") return null;
    if (typeof val === "number" && Number.isFinite(val)) {
      return val < 1e12 ? val * 1000 : val;
    }
    if (typeof val === "string") {
      const trimmed = val.trim();
      if (!trimmed) return null;
      const numeric = Number(trimmed);
      if (Number.isFinite(numeric) && /^\d+(\.\d+)?$/.test(trimmed)) {
        return numeric < 1e12 ? numeric * 1000 : numeric;
      }
      const parsed = Date.parse(trimmed);
      return Number.isNaN(parsed) ? null : parsed;
    }
    return null;
  }

  // Date.parse retains only milliseconds. Preserve the next three ISO-8601
  // fractional digits: the hub orders at microsecond precision, truncating
  // any additional digits. Numeric/non-standard dates have only the precision
  // supplied by their JavaScript number/Date representation.
  function timestampOrder(value) {
    const ms = parseTimestampMs(value);
    if (ms === null) return null;
    const match = typeof value === "string"
      ? value.trim().match(/T\d{2}:\d{2}:\d{2}\.(\d+)(?:Z|[+-]\d{2}:?\d{2})$/i)
      : null;
    return { ms, subMs: match ? match[1].slice(3, 6).replace(/0+$/, "") : "" };
  }

  function compareTimestamps(a, b) {
    if (!a || !b) return a ? 1 : b ? -1 : 0;
    if (a.ms !== b.ms) return a.ms < b.ms ? -1 : 1;
    const length = Math.max(a.subMs.length, b.subMs.length);
    const left = a.subMs.padEnd(length, "0");
    const right = b.subMs.padEnd(length, "0");
    return left < right ? -1 : left > right ? 1 : 0;
  }

  function pad2(n) {
    return n < 10 ? "0" + n : String(n);
  }

  function formatUtcFull(ms) {
    if (ms === null || ms === undefined) return "--";
    const d = new Date(ms);
    if (Number.isNaN(d.getTime())) return "--";
    return (
      d.getUTCFullYear() + "-" +
      pad2(d.getUTCMonth() + 1) + "-" +
      pad2(d.getUTCDate()) + " " +
      pad2(d.getUTCHours()) + ":" +
      pad2(d.getUTCMinutes()) + ":" +
      pad2(d.getUTCSeconds()) + "Z"
    );
  }

  function formatUtcTime(ms) {
    if (ms === null || ms === undefined) return "--";
    const d = new Date(ms);
    if (Number.isNaN(d.getTime())) return "--";
    return (
      pad2(d.getUTCHours()) + ":" +
      pad2(d.getUTCMinutes()) + ":" +
      pad2(d.getUTCSeconds()) + "Z"
    );
  }

  function formatDurationMs(deltaMs) {
    if (deltaMs === null || deltaMs === undefined || !Number.isFinite(deltaMs)) {
      return "--";
    }
    const sign = deltaMs < 0 ? "-" : "";
    const absMs = Math.abs(deltaMs);
    if (absMs < 1000) {
      return sign + (absMs > 0 && absMs < 1 ? absMs.toFixed(3).replace(/0+$/, "").replace(/\.$/, "") : Math.round(absMs)) + "ms";
    }
    const totalSec = absMs / 1000;
    if (totalSec < 60) {
      return sign + (totalSec < 10 ? totalSec.toFixed(1) : Math.round(totalSec)) + "s";
    }
    const mins = Math.floor(totalSec / 60);
    const secs = Math.round(totalSec % 60);
    if (mins < 60) {
      return sign + mins + "m " + pad2(secs) + "s";
    }
    const hrs = Math.floor(mins / 60);
    const remMins = mins % 60;
    return sign + hrs + "h " + pad2(remMins) + "m";
  }

  function lagBadgeClass(lagMs) {
    if (lagMs === null || lagMs === undefined || !Number.isFinite(lagMs)) {
      return "badge";
    }
    if (lagMs < 0) return "badge badge-amber"; // Clock skew, not a healthy lag.
    if (lagMs <= 15000) return "badge badge-emerald";
    if (lagMs <= 300000) return "badge badge-amber";
    return "badge badge-red";
  }

  function shortId(id) {
    if (!id) return "--";
    const str = String(id);
    return str.length > 12 ? str.slice(0, 12) + "..." : str;
  }

  function parseDataObject(raw) {
    if (raw === null || raw === undefined) return null;
    if (typeof raw === "object") return raw;
    if (typeof raw === "string") {
      const trimmed = raw.trim();
      if (!trimmed) return null;
      try {
        const parsed = JSON.parse(trimmed);
        return typeof parsed === "object" && parsed !== null ? parsed : { value: parsed };
      } catch (_err) {
        return { raw: trimmed };
      }
    }
    return { value: raw };
  }

  function formatDataSummary(dataObj) {
    if (!dataObj || typeof dataObj !== "object") return "--";
    const entries = Object.entries(dataObj);
    if (entries.length === 0) return "{}";
    const parts = [];
    for (const [k, v] of entries) {
      if (v === null || v === undefined) {
        parts.push(k + "=null");
      } else if (typeof v === "number") {
        const formatted = Number.isInteger(v) ? String(v) : v.toFixed(4).replace(/\.?0+$/, "");
        parts.push(k + "=" + formatted);
      } else if (typeof v === "boolean" || typeof v === "string") {
        const str = String(v);
        parts.push(k + "=" + (str.length > 28 ? str.slice(0, 28) + "..." : str));
      } else if (typeof v === "object") {
        const nested = Object.entries(v)
          .slice(0, 3)
          .map(([nk, nv]) => {
            if (typeof nv === "number" && !Number.isInteger(nv)) {
              return nk + ":" + nv.toFixed(4).replace(/\.?0+$/, "");
            }
            return nk + ":" + String(nv);
          })
          .join(",");
        parts.push(k + "={" + nested + "}");
      }
      if (parts.length >= 6) break;
    }
    return parts.join(" · ");
  }

  function getAssetColor(assetId) {
    const key = String(assetId || "unknown");
    if (state.assetColorMap.has(key)) {
      return state.assetColorMap.get(key);
    }
    const color = TRACK_PALETTE[state.assetColorMap.size % TRACK_PALETTE.length];
    state.assetColorMap.set(key, color);
    return color;
  }

  function extractPosition(obj) {
    if (!obj || typeof obj !== "object") return null;
    const candidates = [
      obj,
      obj.position,
      obj.coords,
      obj.location,
      obj.pos
    ];

    for (const c of candidates) {
      if (!c || typeof c !== "object") continue;
      const lat = c.lat ?? c.latitude;
      const lon = c.lon ?? c.lng ?? c.longitude;
      if (lat !== undefined || lon !== undefined) {
        if (typeof lat === "number" && typeof lon === "number" && Number.isFinite(lat) && Number.isFinite(lon) &&
            lat >= -90 && lat <= 90 && lon >= -180 && lon <= 180) {
          return { mode: "GEO", x: lon, y: lat, lat, lon };
        }
        return null; // Do not reinterpret invalid geographic coordinates as local coordinates.
      }
    }

    for (const c of candidates) {
      if (!c || typeof c !== "object") continue;
      const x = c.x;
      const y = c.y;
      if (typeof x === "number" && typeof y === "number" && Number.isFinite(x) && Number.isFinite(y)) {
        return { mode: "LOCAL", x, y };
      }
    }

    return null;
  }

  // ---- Data Normalization ----

  function normalizeObservations(payload) {
    const list = Array.isArray(payload)
      ? payload
      : Array.isArray(payload?.observations)
        ? payload.observations
        : Array.isArray(payload?.items)
          ? payload.items
          : [];

    return list.map((item, index) => {
      const observedRaw = item.observed_at ?? item.timestamp ?? item.ts ?? null;
      const receivedRaw = item.received_at ?? item.ingested_at ?? null;
      const observedOrder = timestampOrder(observedRaw);
      const receivedOrder = timestampOrder(receivedRaw);
      const observedMs = observedOrder?.ms ?? null;
      const receivedMs = receivedOrder?.ms ?? null;
      const lagMs = observedOrder && receivedOrder
        ? receivedMs - observedMs +
          (Number(receivedOrder.subMs.padEnd(3, "0")) - Number(observedOrder.subMs.padEnd(3, "0"))) / 1000
        : null;
      const dataObj = parseDataObject(item.data ?? item.payload ?? null);
      const kind = String(item.kind ?? item.type ?? "unknown");

      return {
        eventId: String(item.event_id ?? item.id ?? ""),
        assetId: String(item.asset_id ?? "unknown"),
        seq: item.seq ?? item.sequence ?? null,
        kind,
        observedMs,
        observedOrder,
        // Hub ledger is ordered by database insertion ID descending, not sequence.
        receiptOrder: -index,
        receivedMs,
        lagMs,
        data: dataObj,
        position: kind === "position" ? (extractPosition(dataObj) || extractPosition(item)) : null
      };
    });
  }

  function normalizeAssets(payload, observations) {
    const list = Array.isArray(payload)
      ? payload
      : Array.isArray(payload?.assets)
        ? payload.assets
        : Array.isArray(payload?.items)
          ? payload.items
          : [];

    return list.map((item) => {
      const assetId = String(item.asset_id ?? item.id ?? "unknown");
      const lastEventId = String(item.last_event_id ?? "");
      // Inventory's last_received_at is the maximum receipt over ALL events,
      // not necessarily the receipt of last_event_id. Never subtract them.
      const matchingObs = lastEventId
        ? observations.find((obs) => obs.assetId === assetId && obs.eventId === lastEventId)
        : null;
      const lastObservedRaw = item.last_observed_at ?? item.latest_observed_at ?? item.observed_at ?? null;
      const observedOrder = timestampOrder(lastObservedRaw);
      const lastObservedMs = observedOrder?.ms ?? null;
      const lastReceivedMs = parseTimestampMs(
        item.last_received_at ?? item.latest_received_at ?? item.received_at ?? null
      );
      const rawCount = item.event_count ?? item.observation_count ?? item.count ?? null;
      const eventCount = typeof rawCount === "number" ? rawCount : Number(rawCount);
      const latestKind = String(item.latest_kind ?? item.last_kind ?? item.kind ?? "unknown");
      const dataObj = parseDataObject(item.latest_data ?? item.last_data ?? item.data ?? null);

      return {
        assetId,
        lastEventId,
        lastObservedMs,
        observedOrder,
        lastReceivedMs,
        lagMs: matchingObs?.lagMs ?? null,
        // An inventory event absent from the 50-row window predates its rows
        // in database receipt order. The inventory timestamps are not paired.
        receiptOrder: matchingObs?.receiptOrder ?? -Infinity,
        eventCount: Number.isFinite(eventCount) ? eventCount : 0,
        latestKind,
        position: latestKind === "position" ? (extractPosition(dataObj) || extractPosition(item)) : null
      };
    });
  }

  // ---- Operator Alert & Status ----

  function setAlert(level, message, metaText) {
    dom.alertBar.hidden = false;
    dom.alertBar.className = "alert-bar alert-" + level;
    dom.alertText.textContent = message;
    dom.alertMeta.textContent = metaText || level.toUpperCase();
  }

  function setHubStatus(label, subText, accentClass) {
    dom.kpiStatus.textContent = label;
    dom.kpiStatusSub.textContent = subText;
    dom.kpiStatusCard.className = "kpi-card" + (accentClass ? " " + accentClass : "");
  }

  function updatePollButton() {
    dom.pollToggleBtn.setAttribute("aria-pressed", state.autoPoll ? "true" : "false");
    dom.pollToggleBtn.classList.toggle("btn-toggle-active", state.autoPoll);
    dom.pollToggleLabel.textContent = state.autoPoll ? "Auto-Poll: 5s" : "Auto-Poll: Off";
  }

  function stopAutoPoll() {
    state.autoPoll = false;
    if (state.pollTimerId !== null) {
      window.clearInterval(state.pollTimerId);
      state.pollTimerId = null;
    }
    updatePollButton();
  }

  function startAutoPoll() {
    if (!state.token) {
      setAlert("warn", "Enter a bearer token before enabling auto-poll.", "TOKEN REQUIRED");
      stopAutoPoll();
      return;
    }
    state.autoPoll = true;
    updatePollButton();
    if (state.pollTimerId !== null) {
      window.clearInterval(state.pollTimerId);
    }
    state.pollTimerId = window.setInterval(() => {
      if (state.token && !state.inFlight) {
        fetchTelemetry();
      }
    }, POLL_INTERVAL_MS);
    if (!state.inFlight) {
      fetchTelemetry();
    }
  }

  // ---- Network Fetching ----

  function cancelRequests() {
    state.requestSeq += 1;
    if (state.requestController) state.requestController.abort();
    state.requestController = null;
    state.inFlight = false;
    dom.refreshBtn.disabled = false;
    dom.refreshBtn.textContent = "Refresh";
  }

  async function apiGet(path, token, signal) {
    const response = await fetch(path, {
      signal,
      method: "GET",
      headers: {
        "Authorization": "Bearer " + token,
        "Accept": "application/json"
      },
      cache: "no-store"
    });

    if (!response.ok) {
      const err = new Error("HTTP " + response.status);
      err.status = response.status;
      throw err;
    }

    try {
      return await response.json();
    } catch (_parseErr) {
      const err = new Error("MALFORMED_JSON");
      err.code = "MALFORMED_JSON";
      throw err;
    }
  }

  async function fetchTelemetry() {
    if (state.inFlight) return;
    const inputToken = dom.tokenInput.value.trim();
    state.token = inputToken;

    if (!state.token) {
      setAlert("warn", "Enter a hub bearer token to query simulated telemetry.", "AUTH NEEDED");
      setHubStatus("STANDBY", "No token provided", "");
      return;
    }

    const seq = ++state.requestSeq;
    const controller = new AbortController();
    state.requestController = controller;
    state.inFlight = true;
    dom.refreshBtn.disabled = true;
    dom.refreshBtn.textContent = "Syncing...";

    try {
      const [assetsPayload, obsPayload] = await Promise.all([
        apiGet("/api/v1/assets", state.token, controller.signal),
        apiGet("/api/v1/observations?limit=" + OBS_LIMIT, state.token, controller.signal)
      ]);

      if (seq !== state.requestSeq) return;

      const observations = normalizeObservations(obsPayload);
      const assets = normalizeAssets(assetsPayload, observations);

      state.observations = observations;
      state.assets = assets;
      state.lastFetchAt = Date.now();

      // Clear selection if selected asset no longer exists
      if (state.selectedAssetId) {
        const exists = assets.some((a) => a.assetId === state.selectedAssetId) ||
          observations.some((o) => o.assetId === state.selectedAssetId);
        if (!exists) state.selectedAssetId = null;
      }

      // A successful read says nothing about unreceived events or backlog health.
      setHubStatus(
        "CONNECTED",
        "Fetched " + formatUtcTime(state.lastFetchAt) + (state.autoPoll ? " · 5s poll" : " · manual"),
        "kpi-emerald"
      );

      setAlert(
        "info",
        "Connected to Field Relay hub. Displaying " +
          assets.length + " simulated asset" + (assets.length === 1 ? "" : "s") +
          " and " + observations.length + " recent observation" + (observations.length === 1 ? "" : "s") + ".",
        "SYNCED " + formatUtcTime(state.lastFetchAt)
      );

      renderAll();
    } catch (err) {
      if (seq !== state.requestSeq) return;
      // Stop the other member of Promise.all when one request fails.
      controller.abort();

      if (err && err.status === 401) {
        stopAutoPoll();
        setHubStatus("AUTH FAILED", "HTTP 401 Unauthorized", "kpi-red");
        setAlert(
          "error",
          "Authentication rejected (HTTP 401). Verify your bearer token and retry. Auto-poll paused.",
          "HTTP 401"
        );
      } else if (err && err.status === 403) {
        stopAutoPoll();
        setHubStatus("FORBIDDEN", "HTTP 403 Forbidden", "kpi-red");
        setAlert(
          "error",
          "Access forbidden for this token (HTTP 403). Check token permissions. Auto-poll paused.",
          "HTTP 403"
        );
      } else if (err && err.status) {
        setHubStatus("HUB ERROR", "HTTP " + err.status, "kpi-red");
        setAlert(
          "error",
          "Hub returned HTTP " + err.status + " while fetching telemetry. Check hub status and retry.",
          "HTTP " + err.status
        );
      } else if (err && err.code === "MALFORMED_JSON") {
        setHubStatus("DATA ERROR", "Invalid JSON payload", "kpi-red");
        setAlert(
          "error",
          "Hub returned malformed JSON from telemetry endpoints.",
          "PARSE ERROR"
        );
      } else {
        setHubStatus("LINK FAULT", "Hub unreachable", "kpi-red");
        setAlert(
          "error",
          "Network error reaching Field Relay hub. Confirm the local hub service is running.",
          "OFFLINE"
        );
      }
    } finally {
      if (seq === state.requestSeq) {
        state.requestController = null;
        state.inFlight = false;
        dom.refreshBtn.disabled = false;
        dom.refreshBtn.textContent = "Refresh";
      }
    }
  }

  // ---- Rendering: KPIs ----

  function renderKpis() {
    const assetCount = state.assets.length;
    const obsLoaded = state.observations.length;
    const totalFromAssets = state.assets.reduce((sum, a) => sum + (a.eventCount || 0), 0);
    const totalStored = Math.max(totalFromAssets, obsLoaded);

    dom.kpiAssets.textContent = String(assetCount);
    const positionedCount = state.assets.filter((a) => a.position !== null).length;
    dom.kpiAssetsSub.textContent = positionedCount + " with position fix";

    dom.kpiObs.textContent = String(totalStored);
    dom.kpiObsSub.textContent = obsLoaded + " in ledger window (limit " + OBS_LIMIT + ")";

    let latestReceiptMs = null;
    for (const a of state.assets) {
      if (a.lastReceivedMs !== null && (latestReceiptMs === null || a.lastReceivedMs > latestReceiptMs)) {
        latestReceiptMs = a.lastReceivedMs;
      }
    }
    for (const o of state.observations) {
      if (o.receivedMs !== null && (latestReceiptMs === null || o.receivedMs > latestReceiptMs)) {
        latestReceiptMs = o.receivedMs;
      }
    }

    if (latestReceiptMs !== null) {
      dom.kpiSync.textContent = formatUtcTime(latestReceiptMs);
      dom.kpiSyncSub.textContent = formatUtcFull(latestReceiptMs);
    } else {
      dom.kpiSync.textContent = "--";
      dom.kpiSyncSub.textContent = "No receipts recorded";
    }
  }

  // ---- Rendering: Tactical Sector Plot (Pure SVG) ----

  function buildTracks() {
    const grouped = new Map();

    function addPoint(assetId, point) {
      if (!grouped.has(assetId)) grouped.set(assetId, []);
      const points = grouped.get(assetId);
      if (point.eventId && points.some((p) => p.eventId === point.eventId)) return;
      points.push(point);
    }

    for (const obs of state.observations) {
      if (obs.kind !== "position" || !obs.position) continue;
      addPoint(obs.assetId, {
        eventId: obs.eventId,
        mode: obs.position.mode,
        x: obs.position.x,
        y: obs.position.y,
        observedMs: obs.observedMs,
        observedOrder: obs.observedOrder,
        receiptOrder: obs.receiptOrder,
        lagMs: obs.lagMs
      });
    }

    // Inventory's data belongs to last_event_id even when the event has
    // fallen outside the recent receipt window. Its receipt time is unknown.
    for (const asset of state.assets) {
      if (asset.latestKind !== "position" || !asset.position) continue;
      addPoint(asset.assetId, {
        eventId: asset.lastEventId,
        mode: asset.position.mode,
        x: asset.position.x,
        y: asset.position.y,
        observedMs: asset.lastObservedMs,
        observedOrder: asset.observedOrder,
        receiptOrder: asset.receiptOrder,
        lagMs: asset.lagMs
      });
    }

    // Observed time first, then the hub's insertion order for exact ties.
    // Inventory events outside the recent window precede the window's rows.
    const comparePoints = (a, b) =>
      compareTimestamps(a.observedOrder, b.observedOrder) ||
      (a.receiptOrder < b.receiptOrder ? -1 : a.receiptOrder > b.receiptOrder ? 1 : 0);
    let newest = null;
    for (const points of grouped.values()) {
      points.sort(comparePoints);
      const latest = points[points.length - 1];
      if (!newest || comparePoints(latest, newest) > 0) newest = latest;
    }
    const plotMode = newest?.mode ?? null;
    const tracks = [];
    let omitted = 0;
    for (const [assetId, points] of grouped.entries()) {
      // Never present an older position as the latest simply because its
      // coordinate system differs from the latest fix.
      if (points[points.length - 1].mode !== plotMode) {
        omitted++;
        continue;
      }
      const filtered = points.filter((p) => p.mode === plotMode);
      tracks.push({
        assetId,
        color: getAssetColor(assetId),
        points: filtered,
        latest: filtered[filtered.length - 1]
      });
    }

    return { mode: plotMode, tracks, omitted };
  }

  function updatePlotReadout(track, mode) {
    dom.plotReadout.replaceChildren();
    const left = createEl("span");

    if (!track) {
      left.textContent = "Select or hover a simulated asset track to inspect coordinates and sync lag.";
    } else {
      const latest = track.latest;
      const coordText = mode === "GEO"
        ? "LAT " + latest.y.toFixed(5) + " · LON " + latest.x.toFixed(5)
        : "X " + latest.x.toFixed(2) + " · Y " + latest.y.toFixed(2);

      const idStrong = createEl("strong", "mono", track.assetId);
      left.appendChild(idStrong);
      left.appendChild(document.createTextNode(
        "  |  " + coordText +
        "  |  PTS " + track.points.length +
        "  |  LAG " + formatDurationMs(latest.lagMs) +
        "  |  OBS " + formatUtcTime(latest.observedMs)
      ));
    }

    dom.plotReadout.appendChild(left);
    dom.plotReadout.appendChild(dom.plotBounds);
  }

  function renderSectorPlot() {
    const svg = dom.sectorSvg;
    svg.replaceChildren();

    const W = 640;
    const H = 400;
    const pad = { left: 56, right: 28, top: 24, bottom: 34 };
    const plotW = W - pad.left - pad.right;
    const plotH = H - pad.top - pad.bottom;
    const cx = pad.left + plotW / 2;
    const cy = pad.top + plotH / 2;

    // Background grid & radar rings
    const bgGroup = createSvgEl("g");
    bgGroup.appendChild(createSvgEl("rect", {
      x: pad.left,
      y: pad.top,
      width: plotW,
      height: plotH,
      fill: "#070c12",
      stroke: "#1c2c40",
      "stroke-width": 1
    }));

    // Grid lines (6x4)
    const cols = 6;
    const rows = 4;
    for (let i = 1; i < cols; i++) {
      const gx = pad.left + (plotW * i) / cols;
      bgGroup.appendChild(createSvgEl("line", {
        x1: gx, y1: pad.top, x2: gx, y2: pad.top + plotH,
        stroke: "#132030", "stroke-width": 1
      }));
    }
    for (let j = 1; j < rows; j++) {
      const gy = pad.top + (plotH * j) / rows;
      bgGroup.appendChild(createSvgEl("line", {
        x1: pad.left, y1: gy, x2: pad.left + plotW, y2: gy,
        stroke: "#132030", "stroke-width": 1
      }));
    }

    // Concentric range rings
    const maxR = Math.min(plotW, plotH) * 0.45;
    for (const factor of [0.33, 0.66, 1.0]) {
      bgGroup.appendChild(createSvgEl("circle", {
        cx, cy, r: (maxR * factor).toFixed(1),
        fill: "none",
        stroke: "#18283b",
        "stroke-width": 1,
        "stroke-dasharray": factor === 1.0 ? "none" : "3 4"
      }));
    }

    // Center crosshairs
    bgGroup.appendChild(createSvgEl("line", {
      x1: pad.left, y1: cy, x2: pad.left + plotW, y2: cy,
      stroke: "#1e334a", "stroke-width": 1, "stroke-dasharray": "4 4"
    }));
    bgGroup.appendChild(createSvgEl("line", {
      x1: cx, y1: pad.top, x2: cx, y2: pad.top + plotH,
      stroke: "#1e334a", "stroke-width": 1, "stroke-dasharray": "4 4"
    }));

    svg.appendChild(bgGroup);

    const { mode, tracks, omitted } = buildTracks();

    dom.plotCountBadge.textContent = tracks.length + (tracks.length === 1 ? " TRACK" : " TRACKS") +
      (omitted ? " · " + omitted + " OTHER MODE" : "");

    if (!mode || tracks.length === 0) {
      dom.plotModeBadge.textContent = "NO FIX";
      dom.plotModeBadge.className = "badge";
      dom.plotBounds.textContent = "GRID: UNBOUNDED";

      const emptyLabel = createSvgEl("text", {
        x: cx,
        y: cy - 6,
        "text-anchor": "middle",
        fill: "#7c93ad",
        "font-family": "ui-monospace, Menlo, Consolas, monospace",
        "font-size": 12,
        "letter-spacing": "0.1em"
      });
      emptyLabel.textContent = "NO SIMULATED POSITION FIXES YET";

      const emptySub = createSvgEl("text", {
        x: cx,
        y: cy + 14,
        "text-anchor": "middle",
        fill: "#4c627a",
        "font-family": "ui-monospace, Menlo, Consolas, monospace",
        "font-size": 10
      });
      emptySub.textContent = "AWAITING TELEMETRY WITH LAT/LON OR X/Y COORDINATES";

      svg.appendChild(emptyLabel);
      svg.appendChild(emptySub);
      updatePlotReadout(null, null);
      return;
    }

    dom.plotModeBadge.textContent = mode === "GEO" ? "GEO LAT/LON" : "LOCAL X/Y";
    dom.plotModeBadge.className = "badge badge-emerald";

    // Compute bounds
    let minX = Infinity, maxX = -Infinity, minY = Infinity, maxY = -Infinity;
    for (const t of tracks) {
      for (const p of t.points) {
        if (p.x < minX) minX = p.x;
        if (p.x > maxX) maxX = p.x;
        if (p.y < minY) minY = p.y;
        if (p.y > maxY) maxY = p.y;
      }
    }

    const defaultSpan = mode === "GEO" ? 0.02 : 20;
    const spanX = maxX - minX;
    const spanY = maxY - minY;
    const padX = spanX > 0 ? spanX * 0.16 : defaultSpan / 2;
    const padY = spanY > 0 ? spanY * 0.16 : defaultSpan / 2;

    minX -= padX;
    maxX += padX;
    minY -= padY;
    maxY += padY;

    const projectX = (val) => pad.left + ((val - minX) / (maxX - minX)) * plotW;
    const projectY = (val) => pad.top + (1 - (val - minY) / (maxY - minY)) * plotH;

    // Axis labels
    const axisGroup = createSvgEl("g");
    const fmtCoord = (v) => (mode === "GEO" ? v.toFixed(3) : v.toFixed(1));

    const axisLabels = [
      { x: pad.left - 6, y: pad.top + 8, anchor: "end", text: fmtCoord(maxY) },
      { x: pad.left - 6, y: cy + 3, anchor: "end", text: fmtCoord((minY + maxY) / 2) },
      { x: pad.left - 6, y: pad.top + plotH, anchor: "end", text: fmtCoord(minY) },
      { x: pad.left, y: pad.top + plotH + 16, anchor: "start", text: fmtCoord(minX) },
      { x: cx, y: pad.top + plotH + 16, anchor: "middle", text: fmtCoord((minX + maxX) / 2) },
      { x: pad.left + plotW, y: pad.top + plotH + 16, anchor: "end", text: fmtCoord(maxX) }
    ];

    for (const lbl of axisLabels) {
      const t = createSvgEl("text", {
        x: lbl.x,
        y: lbl.y,
        "text-anchor": lbl.anchor,
        fill: "#657992",
        "font-family": "ui-monospace, Menlo, Consolas, monospace",
        "font-size": 10
      });
      t.textContent = lbl.text;
      axisGroup.appendChild(t);
    }

    // Cardinal / Axis indicators
    const cardinals = mode === "GEO"
      ? [
          { x: cx, y: pad.top - 7, text: "N" },
          { x: cx, y: pad.top + plotH + 28, text: "S" },
          { x: pad.left + plotW + 12, y: cy + 3, text: "E" }
        ]
      : [
          { x: cx, y: pad.top - 7, text: "+Y" },
          { x: cx, y: pad.top + plotH + 28, text: "-Y" },
          { x: pad.left + plotW + 14, y: cy + 3, text: "+X" }
        ];

    for (const c of cardinals) {
      const ct = createSvgEl("text", {
        x: c.x,
        y: c.y,
        "text-anchor": "middle",
        fill: "#4a617c",
        "font-family": "ui-monospace, Menlo, Consolas, monospace",
        "font-size": 10,
        "font-weight": "700"
      });
      ct.textContent = c.text;
      axisGroup.appendChild(ct);
    }
    svg.appendChild(axisGroup);

    dom.plotBounds.textContent = mode === "GEO"
      ? "LAT [" + fmtCoord(minY) + ".." + fmtCoord(maxY) + "] LON [" + fmtCoord(minX) + ".." + fmtCoord(maxX) + "]"
      : "X [" + fmtCoord(minX) + ".." + fmtCoord(maxX) + "] Y [" + fmtCoord(minY) + ".." + fmtCoord(maxY) + "]";

    // Render tracks (trails + waypoints + latest marker + callsign)
    const tracksGroup = createSvgEl("g");

    for (const track of tracks) {
      const isSelected = state.selectedAssetId === track.assetId;
      const isDimmed = state.selectedAssetId !== null && !isSelected;

      const g = createSvgEl("g", {
        opacity: isDimmed ? "0.28" : "1",
        cursor: "pointer"
      });

      // Trail polyline
      if (track.points.length > 1) {
        const polyPts = track.points
          .map((p) => projectX(p.x).toFixed(1) + "," + projectY(p.y).toFixed(1))
          .join(" ");
        g.appendChild(createSvgEl("polyline", {
          points: polyPts,
          fill: "none",
          stroke: track.color,
          "stroke-width": isSelected ? 2.4 : 1.7,
          "stroke-opacity": 0.72,
          "stroke-dasharray": "4 3"
        }));

        // Historical waypoints
        for (let i = 0; i < track.points.length - 1; i++) {
          const wp = track.points[i];
          g.appendChild(createSvgEl("circle", {
            cx: projectX(wp.x).toFixed(1),
            cy: projectY(wp.y).toFixed(1),
            r: 2.4,
            fill: track.color,
            "fill-opacity": 0.55
          }));
        }
      }

      // Latest fix marker
      const lx = projectX(track.latest.x);
      const ly = projectY(track.latest.y);

      g.appendChild(createSvgEl("circle", {
        cx: lx.toFixed(1),
        cy: ly.toFixed(1),
        r: isSelected ? 11 : 8,
        fill: track.color,
        "fill-opacity": 0.14,
        stroke: track.color,
        "stroke-width": isSelected ? 1.8 : 1.2
      }));

      g.appendChild(createSvgEl("circle", {
        cx: lx.toFixed(1),
        cy: ly.toFixed(1),
        r: 3.6,
        fill: track.color
      }));

      // Callsign label (flip left if near right edge)
      const nearRight = lx > pad.left + plotW - 96;
      const labelX = nearRight ? lx - 12 : lx + 12;
      const labelAnchor = nearRight ? "end" : "start";

      const labelText = createSvgEl("text", {
        x: labelX.toFixed(1),
        y: (ly + 3.5).toFixed(1),
        "text-anchor": labelAnchor,
        fill: "#e6edf6",
        "font-family": "ui-monospace, Menlo, Consolas, monospace",
        "font-size": 11,
        "font-weight": "700"
      });
      labelText.textContent = track.assetId;
      g.appendChild(labelText);

      // Interaction handlers
      g.addEventListener("mouseenter", () => {
        updatePlotReadout(track, mode);
      });
      g.addEventListener("click", () => {
        toggleAssetFilter(track.assetId);
      });

      tracksGroup.appendChild(g);
    }

    svg.appendChild(tracksGroup);

    const activeTrack = state.selectedAssetId
      ? tracks.find((t) => t.assetId === state.selectedAssetId) || null
      : null;
    updatePlotReadout(activeTrack, mode);
  }

  // ---- Rendering: Asset Roster Cards ----

  function renderRoster() {
    dom.rosterCountBadge.textContent = state.assets.length + (state.assets.length === 1 ? " ASSET" : " ASSETS");
    dom.clearFilterBtn.hidden = state.selectedAssetId === null;
    dom.rosterList.replaceChildren();

    if (state.assets.length === 0) {
      const empty = createEl("div", "empty-state");
      empty.textContent = state.token
        ? "No simulated assets returned by /api/v1/assets yet."
        : "No simulated assets loaded yet. Authenticate above to query /api/v1/assets.";
      dom.rosterList.appendChild(empty);
      return;
    }

    const sorted = [...state.assets].sort((a, b) => {
      const ta = a.lastReceivedMs ?? a.lastObservedMs ?? 0;
      const tb = b.lastReceivedMs ?? b.lastObservedMs ?? 0;
      return tb - ta;
    });

    for (const asset of sorted) {
      const isSelected = state.selectedAssetId === asset.assetId;
      const card = createEl("button", "asset-card" + (isSelected ? " selected" : ""));
      card.type = "button";
      card.setAttribute("aria-pressed", isSelected ? "true" : "false");

      const top = createEl("div", "asset-card-top");
      const idWrap = createEl("div", "asset-id-wrap");

      const swatch = createEl("span", "asset-swatch");
      swatch.style.backgroundColor = getAssetColor(asset.assetId);

      const idEl = createEl("span", "asset-id", asset.assetId);
      idWrap.appendChild(swatch);
      idWrap.appendChild(idEl);

      const kindBadge = createEl("span", "badge badge-cyan", asset.latestKind);
      top.appendChild(idWrap);
      top.appendChild(kindBadge);

      const grid = createEl("div", "asset-meta-grid");

      // Sync Lag
      const lagMetric = createEl("div", "asset-metric");
      lagMetric.appendChild(createEl("span", "asset-metric-label", "Latest Event Lag"));
      const lagValWrap = createEl("div");
      lagValWrap.title = asset.lagMs === null
        ? "Unknown: latest event not found with paired timestamps in the recent ledger."
        : "Received minus observed for the latest event; not the current backlog.";
      lagValWrap.appendChild(createEl("span", lagBadgeClass(asset.lagMs), formatDurationMs(asset.lagMs)));
      lagMetric.appendChild(lagValWrap);

      // Event Count
      const countMetric = createEl("div", "asset-metric");
      countMetric.appendChild(createEl("span", "asset-metric-label", "Event Count"));
      countMetric.appendChild(createEl("span", "asset-metric-val", String(asset.eventCount)));

      // Last Observed
      const obsMetric = createEl("div", "asset-metric");
      obsMetric.appendChild(createEl("span", "asset-metric-label", "Last Observed (UTC)"));
      const obsVal = createEl("span", "asset-metric-val", formatUtcTime(asset.lastObservedMs));
      obsVal.title = formatUtcFull(asset.lastObservedMs);
      obsMetric.appendChild(obsVal);

      // Last Received
      const recMetric = createEl("div", "asset-metric");
      recMetric.appendChild(createEl("span", "asset-metric-label", "Last Received (UTC)"));
      const recVal = createEl("span", "asset-metric-val", formatUtcTime(asset.lastReceivedMs));
      recVal.title = formatUtcFull(asset.lastReceivedMs);
      recMetric.appendChild(recVal);

      grid.appendChild(lagMetric);
      grid.appendChild(countMetric);
      grid.appendChild(obsMetric);
      grid.appendChild(recMetric);

      card.appendChild(top);
      card.appendChild(grid);

      card.addEventListener("click", () => {
        toggleAssetFilter(asset.assetId);
      });

      dom.rosterList.appendChild(card);
    }
  }

  // ---- Rendering: Observations Ledger Table ----

  function renderLedger() {
    const filtered = state.selectedAssetId
      ? state.observations.filter((o) => o.assetId === state.selectedAssetId)
      : state.observations;

    dom.ledgerFilterBadge.textContent = state.selectedAssetId
      ? "ASSET: " + state.selectedAssetId
      : "ALL ASSETS";
    dom.ledgerFilterBadge.className = state.selectedAssetId ? "badge badge-cyan" : "badge";
    dom.ledgerCountBadge.textContent = filtered.length + (filtered.length === 1 ? " ROW" : " ROWS");

    dom.ledgerTbody.replaceChildren();

    if (filtered.length === 0) {
      const tr = createEl("tr");
      const td = createEl("td", "empty-state");
      td.colSpan = 8;
      td.textContent = state.selectedAssetId
        ? "No recent observations in window for asset " + state.selectedAssetId + "."
        : "No observations recorded yet.";
      tr.appendChild(td);
      dom.ledgerTbody.appendChild(tr);
      return;
    }

    for (const obs of filtered) {
      const tr = createEl("tr");

      const tdObs = createEl("td", null, formatUtcFull(obs.observedMs));
      const tdRec = createEl("td", "col-muted", formatUtcFull(obs.receivedMs));

      const tdLag = createEl("td");
      tdLag.appendChild(createEl("span", lagBadgeClass(obs.lagMs), formatDurationMs(obs.lagMs)));

      const tdAsset = createEl("td", null, obs.assetId);
      const tdSeq = createEl("td", "col-muted", obs.seq !== null && obs.seq !== undefined ? String(obs.seq) : "--");

      const tdKind = createEl("td");
      tdKind.appendChild(createEl("span", "badge badge-cyan", obs.kind));

      const tdEventId = createEl("td", "col-muted", shortId(obs.eventId));
      if (obs.eventId) tdEventId.title = String(obs.eventId);

      const tdData = createEl("td", "col-data", formatDataSummary(obs.data));
      if (obs.data) {
        try {
          tdData.title = JSON.stringify(obs.data);
        } catch (_err) {
          // Ignore non-serializable objects
        }
      }

      tr.appendChild(tdObs);
      tr.appendChild(tdRec);
      tr.appendChild(tdLag);
      tr.appendChild(tdAsset);
      tr.appendChild(tdSeq);
      tr.appendChild(tdKind);
      tr.appendChild(tdEventId);
      tr.appendChild(tdData);

      dom.ledgerTbody.appendChild(tr);
    }
  }

  function renderAll() {
    renderKpis();
    renderSectorPlot();
    renderRoster();
    renderLedger();
  }

  // ---- Interactions ----

  function toggleAssetFilter(assetId) {
    state.selectedAssetId = state.selectedAssetId === assetId ? null : assetId;
    renderSectorPlot();
    renderRoster();
    renderLedger();
  }

  function resetTelemetry() {
    state.selectedAssetId = null;
    state.assets = [];
    state.observations = [];
    state.lastFetchAt = null;
    state.assetColorMap.clear();
    renderAll();
    dom.kpiAssets.textContent = "--";
    dom.kpiAssetsSub.textContent = "Awaiting sync";
    dom.kpiObs.textContent = "--";
    dom.kpiObsSub.textContent = "Recent window: 50 max";
  }

  function clearSession() {
    stopAutoPoll();
    cancelRequests();
    state.token = "";
    dom.tokenInput.value = "";
    resetTelemetry();

    setHubStatus("STANDBY", "Token cleared from memory", "");
    setAlert(
      "info",
      "Token cleared from memory and polling stopped. Enter a bearer token to reconnect.",
      "CLEARED"
    );

    dom.tokenInput.focus();
  }

  dom.authForm.addEventListener("submit", (event) => {
    event.preventDefault();
    fetchTelemetry();
  });

  dom.tokenInput.addEventListener("input", () => {
    stopAutoPoll();
    cancelRequests();
    state.token = dom.tokenInput.value.trim();
    resetTelemetry();
    setHubStatus("STANDBY", "Token changed · polling paused", "");
    setAlert("info", "Token changed. Click Refresh to load telemetry; auto-poll is paused.", "TOKEN CHANGED");
  });

  dom.clearTokenBtn.addEventListener("click", () => {
    clearSession();
  });

  dom.pollToggleBtn.addEventListener("click", () => {
    state.token = dom.tokenInput.value.trim();
    if (state.autoPoll) {
      stopAutoPoll();
      setAlert("info", "Auto-poll paused. Click Refresh for manual updates.", "PAUSED");
    } else {
      startAutoPoll();
    }
  });

  dom.clearFilterBtn.addEventListener("click", () => {
    state.selectedAssetId = null;
    renderSectorPlot();
    renderRoster();
    renderLedger();
  });

  // Initial standby render (no network calls before token is entered)
  updatePollButton();
  renderSectorPlot();
})();
