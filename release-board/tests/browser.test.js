import test from "node:test";
import assert from "node:assert/strict";
import { cp, readFile, rm } from "node:fs/promises";
import path from "node:path";
import { pathToFileURL, fileURLToPath } from "node:url";
import { testDirectory } from "./helpers.js";
import { validateState } from "../shared/domain.js";

const root = fileURLToPath(new URL("../", import.meta.url));

// A minimal DOM exercises the actual browser module and its click handlers without
// third-party dependencies or a browser binary. It is not a visual browser test.
class Element {
  constructor(tag = "div", text = "") {
    this.tagName = tag.toUpperCase();
    this.children = [];
    this.listeners = {};
    this.attributes = {};
    this.text = text;
    this.value = "";
  }
  set textContent(value) { this.text = String(value); this.children = []; }
  get textContent() { return this.text + this.children.map((child) => child.textContent).join(""); }
  append(...children) { this.children.push(...children); }
  replaceChildren(...children) { this.text = ""; this.children = children; }
  setAttribute(name, value) { this.attributes[name] = String(value); }
  addEventListener(name, callback) { (this.listeners[name] ||= []).push(callback); }
  click() { for (const callback of this.listeners.click || []) callback({ target: this, preventDefault() {} }); }
  scrollIntoView() {}
  focus() {}
}

async function runApp({ pathname, search, desktop = true }) {
  const directory = await testDirectory("browser-");
  await cp(path.join(root, "public"), directory, { recursive: true });
  await cp(path.join(root, "shared"), path.join(directory, "shared"), { recursive: true });
  const elements = new Map();
  const requests = [];
  const document = {
    querySelector(selector) {
      if (!elements.has(selector)) elements.set(selector, new Element());
      return elements.get(selector);
    },
    createElement(tag) { return new Element(tag); },
    createTextNode(text) { return new Element("#text", text); },
    addEventListener() {},
    body: new Element("body"),
  };
  const storage = new Map();
  Object.assign(globalThis, {
    document,
    location: { pathname, search },
    HTMLElement: Element,
    Option: class extends Element {
      constructor(label, value) { super("option", label); this.value = value; }
    },
    localStorage: {
      getItem: (key) => storage.get(key) ?? null,
      setItem: (key, value) => storage.set(key, String(value)),
    },
    matchMedia: () => ({ matches: !desktop }),
    fetch: async (url) => {
      requests.push(url);
      return {
        ok: true,
        status: 200,
        json: async () => ({
          revision: 0,
          releases: [],
          activity: [],
          checkDefinitions: [],
          statuses: [],
        }),
      };
    },
    EventSource: class {
      addEventListener() {}
      close() {}
    },
    addEventListener() {},
    removeEventListener() {},
  });
  // Avoid Node's BroadcastChannel keeping the test alive; the demo checks property existence.
  delete globalThis.BroadcastChannel;
  try {
    await import(pathToFileURL(path.join(directory, "app.js")).href);
    return { directory, elements, requests, storage };
  } catch (error) {
    await rm(directory, { recursive: true, force: true });
    throw error;
  }
}

test("demo card selection updates the displayed detail and selected state", async () => {
  const { directory, elements } = await runApp({ pathname: "/release-board/", search: "" });
  try {
    const list = elements.get("#release-list");
    const detail = elements.get("#release-detail");
    assert.equal(list.children.length, 3);
    assert.match(detail.textContent, /Power controller/);
    list.children[1].click();
    assert.match(detail.textContent, /Relay firmware/);
    assert.doesNotMatch(detail.textContent, /Power controller/);
    assert.equal(list.children[1].attributes["aria-pressed"], "true");
    assert.equal(list.children[0].attributes["aria-pressed"], "false");
    assert.equal(elements.get("#demo-banner").hidden, false);
  } finally {
    await rm(directory, { recursive: true, force: true });
  }
});

test("demo seed is validated, deterministic, and globally ordered across resets and writes", async () => {
  const { directory, elements, storage } = await runApp({ pathname: "/release-board/", search: "" });
  let client;
  try {
    assert.equal(elements.get("#release-list").children.length, 3, "dashboard rendered the seed");
    const key = "release-board.demo.v1";
    const seed = JSON.parse(storage.get(key));
    assert.equal(validateState(seed), seed);
    assert.equal(seed.releases.length, 3);
    assert.equal(seed.revision, seed.activity.length);
    assert.equal(new Set(seed.activity.map((entry) => entry.id)).size, seed.activity.length);
    assert.deepEqual(seed.activity.map((entry) => entry.revision),
      Array.from({ length: seed.activity.length }, (_, index) => seed.revision - index));
    assert.ok(seed.activity.every((entry, index, entries) => index === 0 || entries[index - 1].at >= entry.at));
    const created = seed.activity.find((entry) => entry.id === "demo-ridge-482-created");
    assert.equal(created.at, "2026-11-28T08:15:00.000Z");
    assert.equal(seed.activity.find((entry) => entry.id === "demo-clinic-219-deployed").at,
      "2026-11-26T16:30:00.000Z");

    const demo = await import(pathToFileURL(path.join(directory, "demo.js")).href);
    client = demo.createDemoClient();
    const loaded = await client.getState(); // load() validates the persisted seed.
    assert.deepEqual(loaded.activity, seed.activity);
    await client.reset();
    assert.deepEqual(JSON.parse(storage.get(key)), seed, "reset reproduces the identical seed");

    const result = await client.createRelease({
      name: "Test release", site: "Test site", version: "1.0", owner: "Test operator",
    });
    const after = JSON.parse(storage.get(key));
    validateState(after);
    assert.equal(result.revision, seed.revision + 1);
    assert.equal(after.activity[0].revision, seed.revision + 1);
    assert.equal(after.activity[0].releaseId, result.release.id);
  } finally {
    client?.close();
    await rm(directory, { recursive: true, force: true });
  }
});

test("root query enables demo and static entry URLs resolve under GitHub Pages", async () => {
  const { directory, elements } = await runApp({ pathname: "/", search: "?demo=1" });
  try {
    assert.equal(elements.get("#demo-banner").hidden, false);
    assert.equal(elements.get("#release-list").children.length, 3);
    const html = await readFile(path.join(directory, "index.html"), "utf8");
    for (const asset of ["./favicon.svg", "./styles.css", "./app.js"]) {
      assert.ok(html.includes(`"${asset}"`));
      assert.equal(new URL(asset, "https://example.github.io/release-board/").pathname, `/release-board/${asset.slice(2)}`);
    }
    for (const module of ["app.js", "demo.js"]) {
      assert.match(await readFile(path.join(directory, module), "utf8"), /from "\.\/shared\/domain\.js"/);
    }
  } finally {
    await rm(directory, { recursive: true, force: true });
  }
});

test("Node root path without demo query uses the server API client", async () => {
  const { directory, elements, requests } = await runApp({ pathname: "/", search: "" });
  try {
    assert.equal(elements.get("#demo-banner").hidden, true);
    assert.deepEqual(requests, ["/api/state"]);
  } finally {
    await rm(directory, { recursive: true, force: true });
  }
});
