import assert from "node:assert/strict";
import { spawn } from "node:child_process";
import { mkdir, mkdtemp, readdir, rm } from "node:fs/promises";
import path from "node:path";
import { fileURLToPath } from "node:url";

const root = fileURLToPath(new URL("../", import.meta.url));
const temporaryRoot = path.join(root, ".test-tmp");
await mkdir(temporaryRoot, { recursive: true });
const directory = await mkdtemp(path.join(temporaryRoot, "smoke-"));
const dataFile = path.join(directory, "board.json");
let running;

try {
  running = await startServer();
  const health = await json(`${running.base}/api/health`);
  assert.equal(health.ok, true);
  const page = await fetch(`${running.base}/`);
  assert.equal(page.status, 200);
  assert.match(await page.text(), /Release Board/);

  const created = await json(`${running.base}/api/releases`, {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({
      name: "Smoke relay",
      site: "Test site",
      version: "1.0.0",
      owner: "Smoke operator",
      actor: "Smoke test",
    }),
  });
  assert.equal(created.release.status, "draft");
  const checked = await json(`${running.base}/api/releases/${created.release.id}/checks/package-staged`, {
    method: "PATCH",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({
      complete: true,
      evidence: "Smoke package on local test media",
      expectedRevision: 1,
    }),
  });
  assert.equal(checked.release.readiness.completeCount, 1);
  await running.stop();

  running = await startServer();
  const restored = await json(`${running.base}/api/releases/${created.release.id}`);
  assert.equal(restored.release.name, "Smoke relay");
  assert.equal(restored.release.checks[0].evidence, "Smoke package on local test media");
  assert.equal(restored.release.revision, 2);
  const exported = await json(`${running.base}/api/export`);
  assert.equal(exported.releases.length, 1);
  assert.deepEqual(await readdir(directory), ["board.json"]);
  await running.stop();
  running = undefined;
  console.log("Smoke passed: CLI start, static/API requests, SIGTERM, restart, persistence, and export.");
} finally {
  if (running) await running.stop().catch(() => {});
  await rm(directory, { recursive: true, force: true });
}

async function startServer() {
  const child = spawn(process.execPath, ["server.js"], {
    cwd: root,
    env: { ...process.env, HOST: "127.0.0.1", PORT: "0", DATA_FILE: dataFile },
    stdio: ["ignore", "pipe", "pipe"],
  });
  child.stdout.setEncoding("utf8");
  child.stderr.setEncoding("utf8");
  let output = "";
  let errors = "";
  child.stderr.on("data", (chunk) => { errors += chunk; });
  const base = await new Promise((resolve, reject) => {
    const timer = setTimeout(() => reject(new Error(`Server startup timed out. ${errors}`)), 5000);
    child.stdout.on("data", (chunk) => {
      output += chunk;
      const match = output.match(/listening on http:\/\/127\.0\.0\.1:(\d+)/);
      if (match) {
        clearTimeout(timer);
        resolve(`http://127.0.0.1:${match[1]}`);
      }
    });
    child.once("error", (error) => {
      clearTimeout(timer);
      reject(error);
    });
    child.once("exit", (code) => {
      clearTimeout(timer);
      reject(new Error(`Server exited before startup (${code}). ${errors}`));
    });
  });
  return {
    base,
    async stop() {
      if (child.exitCode !== null) return;
      await new Promise((resolve, reject) => {
        const timer = setTimeout(() => {
          child.kill("SIGKILL");
          reject(new Error("Graceful shutdown timed out."));
        }, 5000);
        child.once("exit", (code, signal) => {
          clearTimeout(timer);
          if (code === 0) resolve();
          else reject(new Error(`Server shutdown failed: code=${code}, signal=${signal}. ${errors}`));
        });
        child.kill("SIGTERM");
      });
    },
  };
}

async function json(url, options) {
  const response = await fetch(url, options);
  const body = await response.json();
  assert.ok(response.ok, `${response.status}: ${JSON.stringify(body)}`);
  return body;
}
