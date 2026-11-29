import assert from "node:assert/strict";
import {
  mkdtempSync,
  mkdirSync,
  readFileSync,
  rmSync,
  writeFileSync,
} from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import test from "node:test";
import vm from "node:vm";
import ts from "typescript";
import { generateServiceWorker } from "../pwa-build.mjs";

function build(t) {
  const dir = mkdtempSync(join(tmpdir(), "jianjia-pwa-"));
  t.after(() => rmSync(dir, { recursive: true, force: true }));
  mkdirSync(join(dir, "assets"));
  mkdirSync(join(dir, "icons"));
  const files = new Map([
    ["index.html", '<script src="./assets/main-v1.js"></script>'],
    ["assets/main-v1.js", "entry"],
    ["assets/main-v1.css", "styles"],
    ["assets/hls-v1.js", "lazy-player"],
    ["icons/icon.svg", "icon"],
    ["manifest.webmanifest", "{}"],
  ]);
  for (const [file, content] of files) writeFileSync(join(dir, file), content);
  generateServiceWorker(dir);
  return { dir, files, code: readFileSync(join(dir, "sw.js"), "utf8") };
}

function worker(
  code,
  files,
  scope = "https://nvr.test/platform/",
  storage = new Map(),
) {
  let online = true;
  const handlers = new Map();
  let claimed = false;
  const key = (request) =>
    typeof request === "string" ? request : request.url;
  const network = async (request) => {
    if (!online) throw new TypeError("offline");
    const relative = key(request).slice(scope.length);
    if (relative === "index.html") return Response.redirect(scope, 301);
    const file = relative || "index.html";
    return new Response(files.get(file) || "missing", {
      status: files.has(file) ? 200 : 404,
    });
  };
  const caches = {
    keys: async () => [...storage.keys()],
    delete: async (name) => storage.delete(name),
    open: async (name) => {
      if (!storage.has(name)) storage.set(name, new Map());
      const entries = storage.get(name);
      return {
        match: async (request) => entries.get(key(request))?.clone(),
        addAll: async (urls) => {
          const responses = await Promise.all(urls.map(network));
          if (responses.some((r) => !r.ok))
            throw new TypeError("missing precache asset");
          urls.forEach((url, i) => entries.set(url, responses[i]));
        },
      };
    },
  };
  vm.runInNewContext(code, {
    self: {
      registration: { scope },
      clients: {
        claim: async () => {
          claimed = true;
        },
      },
      addEventListener: (name, handler) => handlers.set(name, handler),
      skipWaiting: () => {
        throw new Error("must not discard an open client's assets");
      },
    },
    caches,
    URL,
    Response,
    fetch: network,
  });
  return {
    storage,
    setOnline: (value) => {
      online = value;
    },
    get claimed() {
      return claimed;
    },
    async lifecycle(name) {
      let promise;
      handlers.get(name)({
        waitUntil: (p) => {
          promise = p;
        },
      });
      await promise;
    },
    fetch(path = "", mode = "navigate", method = "GET") {
      let promise;
      handlers.get("fetch")({
        request: { url: new URL(path, scope).href, mode, method },
        respondWith: (p) => {
          promise = p;
        },
      });
      return promise;
    },
  };
}

test("first installation can open HTML, CSS, entry and lazy chunks offline", async (t) => {
  const built = build(t);
  const w = worker(built.code, built.files);
  await w.lifecycle("install");
  await w.lifecycle("activate");
  assert.equal(w.claimed, true);
  w.setOnline(false);
  assert.equal(await (await w.fetch()).text(), built.files.get("index.html"));
  for (const [file, content] of built.files) {
    assert.equal(
      await (
        await w.fetch(file, file === "index.html" ? "navigate" : "cors")
      ).text(),
      content,
    );
  }
});

test("API, media, other apps, external resources and mutations bypass the cache", async (t) => {
  const built = build(t);
  const w = worker(built.code, built.files);
  for (const path of [
    "../api/platform/state",
    "api/session",
    "../video-stream.js",
    "replay/test.mp4",
    "replay/index.m3u8",
    "../other/",
    "https://other.test/assets/main-v1.js",
  ]) {
    assert.equal(w.fetch(path), undefined, path);
  }
  assert.equal(w.fetch("assets/main-v1.js", "cors", "POST"), undefined);
  assert.equal(w.storage.size, 0);
});

test("failed updates preserve the previous complete cache and other app scopes", async (t) => {
  const built = build(t);
  const old = worker(built.code, built.files);
  await old.lifecycle("install");
  const peer = worker(
    built.code,
    built.files,
    "https://nvr.test/platform/:second/",
    old.storage,
  );
  await peer.lifecycle("install");
  await peer.lifecycle("activate");
  assert.equal(old.storage.size, 2);
  writeFileSync(join(built.dir, "assets/main-v1.js"), "changed entry");
  generateServiceWorker(built.dir);
  const nextCode = readFileSync(join(built.dir, "sw.js"), "utf8");
  assert.notEqual(nextCode, built.code);
  const missing = new Map(built.files);
  missing.delete("assets/main-v1.css");
  const failed = worker(nextCode, missing, undefined, old.storage);
  await assert.rejects(failed.lifecycle("install"), /missing precache/);
  assert.equal(old.storage.size, 2);
  old.setOnline(false);
  assert.equal(
    await (await old.fetch("assets/main-v1.js", "cors")).text(),
    "entry",
  );
  const next = worker(nextCode, built.files, undefined, old.storage);
  await next.lifecycle("install");
  assert.equal(old.storage.size, 3);
  await next.lifecycle("activate");
  assert.equal(
    old.storage.size,
    2,
    "only this scope's obsolete revision is removed",
  );
});

test("new online HTML does not overwrite the old atomic offline shell", async (t) => {
  const built = build(t);
  const w = worker(built.code, built.files);
  await w.lifecycle("install");
  const oldHTML = built.files.get("index.html");
  built.files.set("index.html", '<script src="./assets/new.js"></script>');
  assert.notEqual(await (await w.fetch()).text(), oldHTML);
  w.setOnline(false);
  assert.equal(await (await w.fetch()).text(), oldHTML);
  generateServiceWorker(built.dir);
  assert.equal(
    readFileSync(join(built.dir, "sw.js"), "utf8"),
    built.code,
    "build output is reproducible",
  );
});

test("worker-only updates get an isolated revision and cannot erase the active cache on failure", async (t) => {
  const built = build(t);
  const current = worker(built.code, built.files);
  await current.lifecycle("install");
  const template = readFileSync(
    new URL("../src/service-worker.js", import.meta.url),
    "utf8",
  );
  generateServiceWorker(built.dir, template + "\n// Worker-only update\n");
  const nextCode = readFileSync(join(built.dir, "sw.js"), "utf8");
  const revision = (code) => code.match(/const REVISION = (.*);/)[1];
  assert.notEqual(revision(nextCode), revision(built.code));
  const missing = new Map(built.files);
  missing.delete("assets/main-v1.css");
  const next = worker(nextCode, missing, undefined, current.storage);
  await assert.rejects(next.lifecycle("install"), /missing precache/);
  assert.equal(current.storage.size, 1);
  current.setOnline(false);
  assert.equal(
    await (await current.fetch()).text(),
    built.files.get("index.html"),
  );
});

function pwa({ secure = true, ready = "complete", ipad = false } = {}) {
  const listeners = new Map();
  const registrations = [];
  const exports = {};
  const navigator = {
    onLine: true,
    userAgent: ipad ? "Macintosh Version/18.0 Safari/605.1.15" : "Chrome",
    platform: ipad ? "MacIntel" : "Linux",
    maxTouchPoints: ipad ? 5 : 0,
    serviceWorker: {
      register: async (...args) => {
        registrations.push(args);
      },
    },
  };
  const window = {
    isSecureContext: secure,
    navigator,
    matchMedia: () => ({ matches: false, addEventListener() {} }),
    addEventListener: (name, handler) => listeners.set(name, handler),
  };
  const { outputText } = ts.transpileModule(
    readFileSync(new URL("../src/pwa.ts", import.meta.url), "utf8"),
    {
      compilerOptions: {
        module: ts.ModuleKind.CommonJS,
        target: ts.ScriptTarget.ES2022,
      },
    },
  );
  vm.runInNewContext(outputText, {
    exports,
    require: () => ({ ref: (value) => ({ value }) }),
    window,
    navigator,
    document: { readyState: ready, documentElement: { dataset: {} } },
    sessionStorage: {
      getItem() {
        return null;
      },
      setItem() {},
    },
  });
  exports.initPWA();
  return {
    ...exports,
    registrations,
    emit: (name, event) => listeners.get(name)?.(event),
  };
}

test("worker registration handles scripts loaded before and after window load", () => {
  const loaded = pwa();
  assert.equal(loaded.registrations.length, 1);
  const loading = pwa({ ready: "loading" });
  assert.equal(loading.registrations.length, 0);
  loading.emit("load");
  assert.equal(loading.registrations.length, 1);
  const lan = pwa({ secure: false });
  assert.equal(lan.supportsOfflineShell, false);
  assert.equal(lan.registrations.length, 0);
  assert.equal(pwa({ ipad: true }).isIosSafari.value, true);
});

test("install prompts are single use, including rejection and concurrent clicks", async () => {
  const app = pwa();
  let prompts = 0;
  app.emit("beforeinstallprompt", {
    preventDefault() {},
    prompt: async () => {
      prompts++;
      throw new Error("denied");
    },
  });
  await assert.rejects(app.installApp(), /denied/);
  assert.equal(app.canInstall.value, false);
  assert.equal(await app.installApp(), false);
  let finish;
  app.emit("beforeinstallprompt", {
    preventDefault() {},
    prompt: async () => {
      prompts++;
    },
    userChoice: new Promise((resolve) => {
      finish = resolve;
    }),
  });
  const first = app.installApp();
  assert.equal(await app.installApp(), false);
  finish({ outcome: "accepted" });
  assert.equal(await first, true);
  assert.equal(prompts, 2);
});
