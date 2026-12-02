import http from "node:http";
import { readFile, stat } from "node:fs/promises";
import path from "node:path";
import { fileURLToPath } from "node:url";
import {
  CHECK_DEFINITIONS,
  DomainError,
  STATUSES,
} from "../shared/domain.js";
import { ReleaseStore } from "./store.js";

const PUBLIC_ROOT = fileURLToPath(new URL("../public/", import.meta.url));
const SHARED_ROOT = fileURLToPath(new URL("../shared/", import.meta.url));
const MAX_BODY_BYTES = 64 * 1024;
const MIME_TYPES = new Map([
  [".html", "text/html; charset=utf-8"],
  [".css", "text/css; charset=utf-8"],
  [".js", "text/javascript; charset=utf-8"],
  [".svg", "image/svg+xml; charset=utf-8"],
  [".json", "application/json; charset=utf-8"],
  [".png", "image/png"],
  [".ico", "image/x-icon"],
]);

export async function createReleaseServer({
  dataFile,
  heartbeatInterval = 15_000,
  onError = () => {},
} = {}) {
  if (!dataFile) throw new Error("dataFile is required");
  const store = await ReleaseStore.open(dataFile);
  const clients = new Set();
  let closing = false;

  const server = http.createServer(async (request, response) => {
    securityHeaders(response);
    try {
      const url = new URL(request.url, "http://release-board.local");
      if (url.pathname.startsWith("/api/")) {
        await routeApi({ request, response, url, store, clients, heartbeatInterval });
      } else {
        await serveStatic(request, response, url.pathname);
      }
    } catch (error) {
      if (response.headersSent) {
        if (!response.writableEnded) response.end();
        return;
      }
      if (error instanceof DomainError) {
        sendJson(response, error.status, {
          error: { code: error.code, message: error.message, ...(error.details ? { details: error.details } : {}) },
        });
      } else if (error instanceof HttpError) {
        sendJson(
          response,
          error.status,
          { error: { code: error.code, message: error.message } },
          error.allow ? { Allow: error.allow } : {},
        );
      } else {
        onError(error);
        sendJson(response, 500, {
          error: { code: "INTERNAL_ERROR", message: "The server could not complete the request." },
        });
      }
    }
  });
  server.requestTimeout = 15_000;
  server.headersTimeout = 10_000;
  server.keepAliveTimeout = 5_000;
  server.maxRequestsPerSocket = 1000;

  return {
    server,
    store,
    async listen(port = 3000, host = "127.0.0.1") {
      await new Promise((resolve, reject) => {
        const onError = (error) => {
          server.off("listening", onListening);
          reject(error);
        };
        const onListening = () => {
          server.off("error", onError);
          resolve();
        };
        server.once("error", onError);
        server.once("listening", onListening);
        server.listen(port, host);
      });
      return server.address();
    },
    async close() {
      if (closing) return;
      closing = true;
      for (const client of clients) {
        clearInterval(client.heartbeat);
        client.response.end();
      }
      clients.clear();
      if (server.listening) {
        await new Promise((resolve, reject) => {
          server.close((error) => error ? reject(error) : resolve());
          server.closeIdleConnections();
        });
      }
      await store.idle();
    },
  };
}

async function routeApi(context) {
  const { request, response, url, store } = context;
  const { pathname, searchParams } = url;
  const method = request.method;

  if (pathname === "/api/health") {
    requireMethod(method, ["GET"]);
    sendJson(response, 200, {
      ok: true,
      service: "release-board",
      revision: store.snapshot().revision,
      time: new Date().toISOString(),
    });
    return;
  }
  if (pathname === "/api/events") {
    requireMethod(method, ["GET"]);
    openEvents(context);
    return;
  }
  if (pathname === "/api/state") {
    requireMethod(method, ["GET"]);
    sendJson(response, 200, {
      ...store.snapshot(),
      checkDefinitions: CHECK_DEFINITIONS,
      statuses: STATUSES,
      serverTime: new Date().toISOString(),
    });
    return;
  }
  if (pathname === "/api/releases") {
    if (method === "GET") {
      sendJson(response, 200, {
        revision: store.snapshot().revision,
        releases: store.list({
          query: searchParams.get("query") || "",
          status: searchParams.get("status") || "",
          site: searchParams.get("site") || "",
        }),
      });
      return;
    }
    if (method === "POST") {
      const body = await readJson(request);
      const result = await store.create(body);
      sendJson(response, 201, result, { Location: `/api/releases/${result.release.id}` });
      return;
    }
    requireMethod(method, ["GET", "POST"]);
  }
  if (pathname === "/api/export") {
    requireMethod(method, ["GET"]);
    sendJson(response, 200, store.exportState(), {
      "Content-Disposition": 'attachment; filename="release-board-export.json"',
    });
    return;
  }

  const releaseMatch = pathname.match(/^\/api\/releases\/([a-zA-Z0-9_-]{8,80})$/);
  if (releaseMatch) {
    requireMethod(method, ["GET"]);
    sendJson(response, 200, { release: store.get(releaseMatch[1]), revision: store.snapshot().revision });
    return;
  }
  const checkMatch = pathname.match(/^\/api\/releases\/([a-zA-Z0-9_-]{8,80})\/checks\/([a-z-]+)$/);
  if (checkMatch) {
    requireMethod(method, ["PATCH", "POST"]);
    const body = withRevisionHeader(request, await readJson(request));
    sendJson(response, 200, await store.recordCheck(checkMatch[1], checkMatch[2], body));
    return;
  }
  const transitionMatch = pathname.match(/^\/api\/releases\/([a-zA-Z0-9_-]{8,80})\/transitions$/);
  if (transitionMatch) {
    requireMethod(method, ["POST"]);
    const body = withRevisionHeader(request, await readJson(request));
    sendJson(response, 200, await store.transition(transitionMatch[1], body));
    return;
  }
  throw new HttpError(404, "NOT_FOUND", "API route not found.");
}

function openEvents({ request, response, store, clients, heartbeatInterval }) {
  response.writeHead(200, {
    "Content-Type": "text/event-stream; charset=utf-8",
    "Cache-Control": "no-cache, no-store, must-revalidate",
    Connection: "keep-alive",
    "X-Accel-Buffering": "no",
  });
  response.write(`retry: 3000\nevent: ready\ndata: ${JSON.stringify({ revision: store.snapshot().revision })}\n\n`);
  const client = { response, heartbeat: null };
  clients.add(client);
  client.heartbeat = setInterval(() => {
    if (!response.destroyed) response.write(`: heartbeat ${Date.now()}\n\n`);
  }, heartbeatInterval);
  client.heartbeat.unref();
  const unsubscribe = store.subscribe((event) => {
    if (!response.destroyed) response.write(`event: change\ndata: ${JSON.stringify(event)}\n\n`);
  });
  request.on("close", () => {
    clearInterval(client.heartbeat);
    unsubscribe();
    clients.delete(client);
  });
}

async function serveStatic(request, response, pathname) {
  requireMethod(request.method, ["GET", "HEAD"]);
  let decoded;
  try {
    decoded = decodeURIComponent(pathname);
  } catch {
    throw new HttpError(400, "INVALID_PATH", "Static path encoding is invalid.");
  }
  if (decoded.includes("\0") || decoded.includes("\\")) {
    throw new HttpError(400, "INVALID_PATH", "Static path is invalid.");
  }
  const shared = decoded.startsWith("/shared/");
  const root = shared ? SHARED_ROOT : PUBLIC_ROOT;
  const relative = shared ? decoded.slice("/shared/".length) : decoded === "/" ? "index.html" : decoded.slice(1);
  const file = path.resolve(root, relative);
  if (file !== root && !file.startsWith(`${path.resolve(root)}${path.sep}`)) {
    throw new HttpError(403, "FORBIDDEN", "Static path is outside the public directory.");
  }
  if (shared && path.extname(file) !== ".js") {
    throw new HttpError(404, "NOT_FOUND", "Static file not found.");
  }
  let information;
  try {
    information = await stat(file);
  } catch (error) {
    if (error.code === "ENOENT" || error.code === "ENOTDIR") {
      throw new HttpError(404, "NOT_FOUND", "Static file not found.");
    }
    throw error;
  }
  if (!information.isFile()) throw new HttpError(404, "NOT_FOUND", "Static file not found.");
  const type = MIME_TYPES.get(path.extname(file));
  if (!type) throw new HttpError(404, "NOT_FOUND", "Static file not found.");
  response.writeHead(200, {
    "Content-Type": type,
    "Content-Length": information.size,
    "Cache-Control": "no-cache",
  });
  if (request.method === "HEAD") {
    response.end();
    return;
  }
  response.end(await readFile(file));
}

function readJson(request) {
  const type = request.headers["content-type"] || "";
  if (!/^application\/json(?:\s*;\s*charset=(?:utf-8|"utf-8"))?\s*$/i.test(type)) {
    throw new HttpError(415, "UNSUPPORTED_MEDIA_TYPE", "Use Content-Type: application/json.");
  }
  const length = Number(request.headers["content-length"] || 0);
  if (length > MAX_BODY_BYTES) {
    request.resume();
    throw new HttpError(413, "BODY_TOO_LARGE", "JSON request bodies are limited to 64 KiB.");
  }
  return new Promise((resolve, reject) => {
    let size = 0;
    let tooLarge = false;
    const chunks = [];
    request.on("data", (chunk) => {
      if (tooLarge) return;
      size += chunk.length;
      if (size > MAX_BODY_BYTES) {
        tooLarge = true;
        chunks.length = 0;
      } else {
        chunks.push(chunk);
      }
    });
    request.on("end", () => {
      if (tooLarge) {
        reject(new HttpError(413, "BODY_TOO_LARGE", "JSON request bodies are limited to 64 KiB."));
        return;
      }
      try {
        const body = JSON.parse(Buffer.concat(chunks).toString("utf8") || "null");
        if (!body || typeof body !== "object" || Array.isArray(body)) {
          reject(new HttpError(400, "VALIDATION_ERROR", "Request body must be a JSON object."));
          return;
        }
        resolve(body);
      } catch {
        reject(new HttpError(400, "INVALID_JSON", "Request body contains invalid JSON."));
      }
    });
    request.on("aborted", () => reject(new HttpError(400, "REQUEST_ABORTED", "Request was interrupted.")));
    request.on("error", reject);
  });
}

function withRevisionHeader(request, body) {
  const header = request.headers["if-match"];
  if (header === undefined) return body;
  const match = String(header).match(/^(?:W\/)?"?(\d+)"?$/);
  if (!match) throw new HttpError(400, "INVALID_REVISION", "If-Match must contain a numeric release revision.");
  const fromHeader = Number(match[1]);
  if (body.expectedRevision !== undefined && body.expectedRevision !== fromHeader) {
    throw new HttpError(400, "INVALID_REVISION", "Body and If-Match revisions do not agree.");
  }
  return { ...body, expectedRevision: fromHeader };
}

function securityHeaders(response) {
  response.setHeader("X-Content-Type-Options", "nosniff");
  response.setHeader("X-Frame-Options", "DENY");
  response.setHeader("Referrer-Policy", "no-referrer");
  response.setHeader("Cross-Origin-Resource-Policy", "same-origin");
  response.setHeader("Content-Security-Policy", [
    "default-src 'self'",
    "script-src 'self'",
    "style-src 'self'",
    "img-src 'self' data:",
    "connect-src 'self'",
    "object-src 'none'",
    "base-uri 'none'",
    "frame-ancestors 'none'",
    "form-action 'self'",
  ].join("; "));
  response.setHeader("Permissions-Policy", "camera=(), microphone=(), geolocation=()");
}

function sendJson(response, status, body, headers = {}) {
  response.writeHead(status, {
    "Content-Type": "application/json; charset=utf-8",
    "Cache-Control": "no-store",
    ...headers,
  });
  response.end(`${JSON.stringify(body).replaceAll("<", "\\u003c")}\n`);
}

function requireMethod(method, allowed) {
  if (!allowed.includes(method)) {
    const error = new HttpError(405, "METHOD_NOT_ALLOWED", "HTTP method is not allowed for this route.");
    error.allow = allowed.join(", ");
    throw error;
  }
}

class HttpError extends Error {
  constructor(status, code, message) {
    super(message);
    this.status = status;
    this.code = code;
  }
}
