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

async function workspace(request, { role = "admin", hash = "#/devices/device-1/recordings?channel=cam-1", onReveal } = {}) {
  const exports = {};
  let fragment = hash;
  const location = {
    get hash() { return fragment; },
    set hash(value) { fragment = value.startsWith("#") ? value : "#" + value; },
    host: "test.invalid",
  };
  vm.runInNewContext(compiled, {
    exports, URLSearchParams, Date, location,
    history: { replaceState: (_a, _b, hash) => { location.hash = hash; } },
    document: {
      title: "",
      getElementById: id => id === "replay-player" ? { scrollIntoView: () => onReveal?.() } : null,
      createElement: () => ({ canPlayType: () => "probably" }),
    },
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
  const app = exports.default.setup({ user: { id: "test-admin", role } }, { expose() {}, emit() {} });
  app.data.value = {
    ...app.data.value,
    channels: [{ id: "cam-1", device_id: "device-1", name: "测试设备", lens: 1 }],
  };
  app.syncRoute();
  await Vue.nextTick();
  return app;
}

test("WebDAV library form sends credentials once and clears passwords after save or cancel", async () => {
  const calls = [];
  const state = {channels: [], libraries: [], policies: [], health: [], jobs: [], alerts: [], notifications: [], backup_policies: [], bookmarks: [], settings: {}};
  const app = await workspace((path, method, body) => {
    calls.push({path, method, body: body && {...body}});
    return Promise.resolve(path === "state" ? state : {});
  }, {hash: "#libraries"});
  app.newLibrary();
  Object.assign(app.form, {name: "WebDAV", type: "webdav", endpoint: "https://dav.example.test/files/user", prefix: "footage", username: "test-user", password: "test-password", secret_key: "wrong-type-secret"});
  await app.saveLibrary();
  await Vue.nextTick();
  const call = calls.find(c => c.path === "libraries" && c.method === "POST");
  assert.equal(call.body.username, "test-user");
  assert.equal(call.body.password, "test-password");
  assert.equal(call.body.secret_key, undefined);
  assert.equal(app.form.password, undefined);
  assert.equal(app.form.secret_key, undefined);
  assert.equal(app.libraryAddress(call.body), "https://dav.example.test/files/user/footage");
  app.newLibrary();
  app.form.password = "cancelled-password";
  app.modal.value = "";
  await Vue.nextTick();
  assert.equal(app.form.password, undefined);
});

test("S3 library edits allow blank secrets and expose the optional session-token removal", async () => {
  const calls = [];
  const app = await workspace((path, method, body) => {
    calls.push({path, method, body: body && {...body}});
    return Promise.resolve(path === "state" ? {channels: [], libraries: [], health: [], policies: [], settings: {}, jobs: [], alerts: [], backup_policies: [], notifications: [], bookmarks: []} : {});
  }, {hash: "#libraries"});
  app.newLibrary({id: "s3-id", name: "S3", type: "s3", endpoint: "https://s3.example.test", bucket: "footage", prefix: "camera", access_key: "test-access", credential_ref: "library:s3-id", has_session_token: true, quota_bytes: 0});
  assert.equal(app.form.secret_key, undefined);
  Object.assign(app.form, {secret_key: "", session_token: "", clear_session_token: true, password: "wrong-type-password"});
  await app.saveLibrary();
  await Vue.nextTick();
  const call = calls.find(c => c.path === "libraries/s3-id" && c.method === "PUT");
  assert.equal(call.body.access_key, "test-access");
  assert.equal(call.body.secret_key, "");
  assert.equal(call.body.clear_session_token, true);
  assert.equal(call.body.password, undefined);
  assert.equal(app.form.session_token, undefined);
});
const segment = {
  id: "test-segment", channel_id: "cam-1", codec: "h264",
  start: "2026-01-02T01:00:00Z", end: "2026-01-02T01:01:00Z",
  locations: [{ id: "test-location" }],
};
const bookmark = { ...segment, id: "test-bookmark", title: "来访", start: "2026-01-02T01:00:10Z", end: "2026-01-02T01:00:20Z" };

test("bookmark date changes finish loading before locating and preserve the marked range", async () => {
  const reads = [], jobs = [];
  const app = await workspace((path, method, body) => {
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
  const app = await workspace((path, method, body) => {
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
  const app = await workspace((path, method) => {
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

test("selecting a device clip for export keeps the clip and replay context", async () => {
  const app = await workspace(() => Promise.resolve({ segments: [segment], truncated: false }));
  app.activeSegment.value = segment;
  app.openExportForActive();
  await Vue.nextTick();
  assert.equal(app.selectedChannel.value, "cam-1");
  assert.equal(app.rangeChannel.value, "cam-1");
  assert.equal(app.activeSegment.value.id, segment.id);
  assert.equal(app.replayTab.value, "export");
  assert.equal(new Date(app.rangeStart.value).toISOString(), segment.start.replace("Z", ".000Z"));
  assert.equal(new Date(app.rangeEnd.value).toISOString(), segment.end.replace("Z", ".000Z"));
});

test("export submission stays in the replay workspace for admins and shows the queued job", async () => {
  const jobs = [];
  const app = await workspace((path, method, body) => {
    if (path === "jobs" && method === "POST") {
      const job = { id: "export-test", ...body, owner: "test-admin", state: "queued", created: "2026-01-02T01:01:00Z" };
      jobs.push(job);
      return Promise.resolve(job);
    }
    return Promise.resolve({ channels: [{ id: "cam-1", device_id: "device-1", name: "测试设备", lens: 1 }], health: [], policies: [], settings: {}, jobs });
  });
  await app.submitJob("export", { channel_id: "cam-1", start: segment.start, end: segment.end });
  assert.equal(app.page.value, "device");
  assert.equal(app.replayTab.value, "export");
  assert.equal(app.exportJobs.value[0].id, "export-test");
});

test("legacy replay links lead to devices, while member device replay remains available", async () => {
  for (const role of ["admin", "member", "viewer"]) {
    const legacy = await workspace(() => Promise.resolve({}), { role, hash: "#recordings" });
    assert.equal(legacy.page.value, "devices");
    assert.equal(legacy.isReplayPage.value, false);
    assert.equal(legacy.tabs.value.some(([id]) => id === "recordings"), false);
    assert.equal(legacy.mobileTabs.value.some(({ target }) => target === "recordings"), false);
    legacy.go("live");
    assert.equal(legacy.mobileTabs.value.find(({ id }) => id === "live").active, true);
    assert.equal(legacy.mobileTabs.value.find(({ id }) => id === "devices").active, false);
    const device = await workspace(() => Promise.resolve({}), { role });
    assert.equal(device.page.value, "device");
    assert.equal(device.isReplayPage.value, role !== "viewer");
    assert.equal(device.mobileTabs.value.find(({ id }) => id === "devices").active, true);
  }
});

test("canonicalizing the selected lens preserves its loaded index and player", async () => {
  const reads = [];
  const app = await workspace((path) => {
    if (path.startsWith("segments?")) reads.push(path);
    return Promise.resolve({ segments: [segment], truncated: false });
  }, { hash: "#/devices/device-1/recordings" });
  app.loading.value = false;
  app.segments.value = [segment];
  app.activeSegment.value = segment;
  app.replayURL.value = "/existing-replay.mp4";
  app.deviceChannel("cam-1");
  await Vue.nextTick();
  await new Promise(setImmediate);
  assert.equal(reads.length, 0);
  assert.equal(app.segments.value[0].id, segment.id);
  assert.equal(app.replayURL.value, "/existing-replay.mp4");
});

test("manual playback reveals the player while continuous playback preserves scroll position", async () => {
  let reveals = 0;
  const app = await workspace((path, method) => Promise.resolve(
    path === "jobs" && method === "POST" ? { id: "replay", state: "completed", playback_mode: "native" } : {},
  ), { onReveal: () => reveals++ });
  const next = { ...segment, id: "next", start: segment.end, end: "2026-01-02T01:02:00Z" };
  app.segments.value = [segment, next];
  await app.playSelectedSegment(segment);
  await Vue.nextTick();
  assert.equal(reveals, 1);
  app.adjacentSegment(1, true);
  await Vue.nextTick();
  assert.equal(app.activeSegment.value.id, "next");
  assert.equal(reveals, 1);
});

test("changes to another lens keep the authorized current replay; removing it clears playback", async () => {
  const app = await workspace(() => Promise.resolve({ segments: [], truncated: false }));
  const another = { id: "cam-2", device_id: "device-1", lens: 2 };
  app.data.value.channels.push(another);
  app.applyDeviceSelection();
  await Vue.nextTick();
  app.segments.value = [segment];
  app.activeSegment.value = segment;
  app.replayURL.value = "/existing-replay.mp4";
  app.data.value.channels = app.data.value.channels.filter(c => c.id !== "cam-2");
  app.applyDeviceSelection();
  await Vue.nextTick();
  assert.equal(app.segments.value[0].id, segment.id);
  assert.equal(app.replayURL.value, "/existing-replay.mp4");
  app.data.value.channels = [another];
  app.applyDeviceSelection();
  await Vue.nextTick();
  assert.equal(app.selectedChannel.value, "cam-2");
  assert.equal(app.replayURL.value, "");
  assert.equal(app.activeSegment.value, undefined);
});

test("SMB form keeps its share and password while removing other storage credentials", async () => {
  const calls = [];
  const app = await workspace((path, method, body) => {
    calls.push({path, method, body: body && {...body}});
    return Promise.resolve(path === "state" ? {channels: [], libraries: [], health: [], policies: [], settings: {}, jobs: [], alerts: [], backup_policies: [], notifications: [], bookmarks: []} : {});
  }, {hash: "#libraries"});
  app.newLibrary();
  Object.assign(app.form, {type: "smb", name: "NAS", endpoint: "smb://nas:445", share: "recordings", prefix: "front", domain: "WORKGROUP", username: "camera", password: "test-only", secret_key: "wrong-type"});
  await app.saveLibrary();
  const call = calls.find(c => c.path === "libraries" && c.method === "POST");
  assert.equal(call.body.share, "recordings");
  assert.equal(call.body.domain, "WORKGROUP");
  assert.equal(call.body.password, "test-only");
  assert.equal(call.body.secret_key, undefined);
  assert.equal(call.body.webdav_write_mode, undefined);
  assert.equal(app.form.password, undefined);
  assert.equal(app.libraryAddress(call.body), "smb://nas:445/recordings/front");
  app.newLibrary({id: "dav", type: "webdav", quota_bytes: 0});
  assert.equal(app.form.webdav_write_mode, "atomic");
  app.newLibrary({id: "dav", type: "webdav", webdav_write_mode: "direct", quota_bytes: 0});
  assert.equal(app.form.webdav_write_mode, "direct");
});

test("native HLS becomes playable while running and reuses the same player URL on completion", async () => {
  const app = await workspace((path, method) => Promise.resolve(path === "jobs" && method === "POST" ? {id: "native-hls", state: "running", playback_mode: "native", playback_format: "hls", ready: true} : {}));
  await app.playSegment(segment, 0, "native");
  assert.equal(app.replayPending.value, false);
  assert.ok(app.replayURL.value.endsWith("jobs/native-hls/hls/index.m3u8"));
  const current = app.replayURL.value;
  app.updateReplay({id: "native-hls", state: "completed", playback_mode: "native", playback_format: "hls", ready: true});
  assert.equal(app.replayURL.value, current);
  assert.equal(app.replayComplete.value, true);
});

test("native progressive seek waits for the requested range and applies it only once", async () => {
  const app = await workspace((path, method) => Promise.resolve(path === "jobs" && method === "POST" ? {id: "native-hls", state: "running", playback_mode: "native", playback_format: "hls", ready: true} : {}));
  await app.playSegment(segment, 20, "native");
  let end = 4, plays = 0, pauses = 0;
  const video = {currentTime: 0, duration: Infinity, seekable: {length: 1, start: () => 0, end: () => end}, pause: () => {pauses++}, play: () => {plays++; return Promise.resolve()}};
  app.replayVideo.value = video;
  app.applyReplaySeek();
  assert.equal(video.currentTime, 0);
  assert.equal(pauses, 1);
  end = 30;
  app.applyReplaySeek();
  assert.equal(video.currentTime, 20);
  assert.equal(plays, 1);
  video.currentTime = 21;
  app.applyReplaySeek();
  assert.equal(video.currentTime, 21);
});
