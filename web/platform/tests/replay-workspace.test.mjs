import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import test from "node:test";
import vm from "node:vm";
import ts from "typescript";
import { compileScript, parse } from "@vue/compiler-sfc";
import * as Vue from "vue";

function transpile(source) {
  return ts.transpileModule(source, {
    compilerOptions: { module: ts.ModuleKind.CommonJS, target: ts.ScriptTarget.ES2022 },
  }).outputText;
}
const devices = {};
vm.runInNewContext(transpile(readFileSync(new URL("../src/devices.ts", import.meta.url), "utf8")), { exports: devices, URLSearchParams });
const { descriptor } = parse(readFileSync(new URL("../src/App.vue", import.meta.url), "utf8"));
const compiled = transpile(compileScript(descriptor, { id: "workspace-test" }).content);

function workspace(request) {
  const exports = {};
  const location = { hash: "#recordings", host: "test.invalid" };
  vm.runInNewContext(compiled, {
    exports, URLSearchParams, Date, location,
    history: { replaceState: (_a, _b, hash) => { location.hash = hash; } },
    document: { title: "", getElementById: () => null, createElement: () => ({ canPlayType: () => "probably" }) },
    window: { innerWidth: 1280, scrollTo() {} },
    setTimeout: () => 0, clearTimeout() {}, clearInterval() {},
    require(name) {
      if (name === "vue") return { ...Vue, onMounted() {}, onBeforeUnmount() {} };
      if (name === "./devices") return devices;
      if (name === "./api") return { API: "/api/platform/", request };
      if (name === "./pwa") return { isOnline: Vue.ref(true), themeState: Vue.ref("light") };
      return {};
    },
  });
  return exports.default.setup({ user: { id: "test-admin", role: "admin" } }, { expose() {}, emit() {} });
}
const segment = {
  id: "test-segment", channel_id: "cam-1", codec: "h264",
  start: "2026-01-02T01:00:00Z", end: "2026-01-02T01:01:00Z",
  locations: [{ id: "test-location" }],
};
const bookmark = { ...segment, id: "test-bookmark", title: "来访", start: "2026-01-02T01:00:10Z", end: "2026-01-02T01:00:20Z" };

test("bookmark date changes finish loading before locating and preserve the marked range", async () => {
  const reads = [], jobs = [];
  const app = workspace((path, method, body) => {
    if (path.startsWith("segments?")) return new Promise(resolve => reads.push(resolve));
    if (path === "jobs" && method === "POST") {
      jobs.push(body);
      return Promise.resolve({ id: "replay", state: "completed", playback_mode: "native" });
    }
    return Promise.resolve({});
  });
  app.loading.value = false;
  const pending = app.jumpToBookmark(bookmark);
  await Vue.nextTick();
  await Vue.nextTick();
  await new Promise(setImmediate);
  assert.equal(reads.length, 2, "filter watcher and explicit locate each request the target day");
  reads[0]({ segments: [segment], truncated: false });
  await Vue.nextTick();
  assert.equal(jobs.length, 0, "an obsolete index response must not start playback");
  reads[1]({ segments: [segment], truncated: false });
  await pending;
  assert.equal(jobs.length, 1);
  assert.equal(jobs[0].source, "test-location");
  assert.equal(app.requestedSeek.value, 10);
  assert.equal(new Date(app.rangeStart.value).toISOString(), bookmark.start.replace("Z", ".000Z"));
  assert.equal(new Date(app.rangeEnd.value).toISOString(), bookmark.end.replace("Z", ".000Z"));
});

test("navigation during bookmark loading cannot start an old playback", async () => {
  const reads = [], jobs = [];
  const app = workspace((path, method, body) => {
    if (path.startsWith("segments?")) return new Promise(resolve => reads.push(resolve));
    if (path === "jobs" && method === "POST") jobs.push(body);
    return Promise.resolve({});
  });
  app.loading.value = false;
  const pending = app.jumpToBookmark(bookmark);
  await Vue.nextTick();
  await Vue.nextTick();
  await new Promise(setImmediate);
  app.go("devices");
  await Vue.nextTick();
  for (const resolve of reads) resolve({ segments: [segment], truncated: false });
  await pending;
  assert.equal(jobs.length, 0);
  assert.equal(app.replayURL.value, "");
  assert.equal(app.rangeStart.value, "");
});

test("changing filters during bookmark job creation cannot restore an old time range", async () => {
  let completeJob;
  const app = workspace((path, method) => {
    if (path.startsWith("segments?")) return Promise.resolve({ segments: [segment], truncated: false });
    if (path === "jobs" && method === "POST") return new Promise(resolve => { completeJob = resolve; });
    return Promise.resolve({});
  });
  app.loading.value = false;
  const pending = app.jumpToBookmark(bookmark);
  await new Promise(setImmediate);
  assert.equal(typeof completeJob, "function");
  app.selectedLibrary.value = "another-library";
  await Vue.nextTick();
  completeJob({ id: "old-replay", state: "completed", playback_mode: "native" });
  await pending;
  assert.equal(app.replayURL.value, "");
  assert.equal(app.rangeStart.value, "");
  assert.equal(app.activeSegment.value, undefined);
});

test("selecting a clip from all cameras for export keeps the clip and replay context", async () => {
  const app = workspace(() => Promise.resolve({ segments: [segment], truncated: false }));
  app.activeSegment.value = segment;
  app.openExportForActive();
  await Vue.nextTick();
  assert.equal(app.selectedChannel.value, "");
  assert.equal(app.rangeChannel.value, "cam-1");
  assert.equal(app.activeSegment.value.id, segment.id);
  assert.equal(app.replayTab.value, "export");
  assert.equal(new Date(app.rangeStart.value).toISOString(), segment.start.replace("Z", ".000Z"));
  assert.equal(new Date(app.rangeEnd.value).toISOString(), segment.end.replace("Z", ".000Z"));
});

test("export submission stays in the replay workspace for admins and shows the queued job", async () => {
  const jobs = [];
  const app = workspace((path, method, body) => {
    if (path === "jobs" && method === "POST") {
      const job = { id: "export-test", ...body, owner: "test-admin", state: "queued", created: "2026-01-02T01:01:00Z" };
      jobs.push(job);
      return Promise.resolve(job);
    }
    return Promise.resolve({ channels: [], health: [], policies: [], settings: {}, jobs });
  });
  await app.submitJob("export", { channel_id: "cam-1", start: segment.start, end: segment.end });
  assert.equal(app.page.value, "recordings");
  assert.equal(app.replayTab.value, "export");
  assert.equal(app.exportJobs.value[0].id, "export-test");
});
