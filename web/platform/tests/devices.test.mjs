import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import test from "node:test";
import vm from "node:vm";
import ts from "typescript";
const exports = {};
const { outputText } = ts.transpileModule(
  readFileSync(new URL("../src/devices.ts", import.meta.url), "utf8"),
  {
    compilerOptions: {
      module: ts.ModuleKind.CommonJS,
      target: ts.ScriptTarget.ES2022,
    },
  },
);
vm.runInNewContext(outputText, { exports, URLSearchParams });
const { groupDevices, deviceHash, parseDeviceRoute, selectDeviceChannel } =
  exports;

test("device summary distinguishes paused, receiving, unknown and partially failed recording", () => {
  const channels = [{ id: "one" }, { id: "two" }];
  const summary = (one, two) => exports.deviceHealthSummary(channels, [
    { id: "one", state: one }, { id: "two", state: two },
  ]);
  assert.equal(summary("idle", "idle").label, "录像暂停");
  assert.equal(summary("receiving", "unknown").label, "正在接收画面");
  assert.equal(summary("unknown", "unknown").label, "等待检测");
  assert.equal(summary("recording", "recording").label, "2/2 路录像");
  for (const issue of ["stalled", "auth_required", "storage_unavailable", "unavailable"]) {
    assert.equal(summary("recording", issue).label, "需关注");
    assert.equal(summary("recording", issue).recording, 1);
    assert.equal(summary("recording", issue).tone, "amber");
  }
});

test("physical devices group lenses once and preserve stable lens order", () => {
  const devices = groupDevices([
    { id: "b", device_id: "dual", name: "庭院 · 镜头 2", lens: 2 },
    { id: "a", device_id: "dual", name: "庭院 · 镜头 1", lens: 1 },
    { id: "solo", name: "客厅" },
  ]);
  assert.equal(devices.length, 2);
  assert.equal(devices[0].name, "庭院");
  assert.equal(devices[0].channels.map((c) => c.id).join(","), "a,b");
  assert.equal(devices[1].id, "solo");
});

test("device deep links preserve encoded identity and selected lens", () => {
  const id = "摄像头 /?&%";
  const hash = deviceHash(id, "recordings", "镜头 /&?");
  const route = parseDeviceRoute(hash, "member");
  assert.equal(route.deviceId, id);
  assert.equal(route.section, "recordings");
  assert.equal(route.channelId, "镜头 /&?");
  for (const bad of [
    "#/devices/%ZZ/live",
    "#/devices//live",
    "#/devices/a/delete",
    "#recordings",
  ])
    assert.equal(parseDeviceRoute(bad, "admin"), null);
});

test("restricted roles never select administrative device sections", () => {
  assert.equal(
    parseDeviceRoute(deviceHash("device", "recordings"), "unknown").section,
    "live",
  );
  for (const role of ["viewer", "member"])
    for (const section of ["controls", "settings"]) {
      assert.equal(
        parseDeviceRoute(deviceHash("device", section), role).section,
        "live",
      );
    }
  assert.equal(
    parseDeviceRoute(deviceHash("device", "recordings"), "viewer").section,
    "live",
  );
  assert.equal(
    parseDeviceRoute(deviceHash("device", "recordings"), "member").section,
    "recordings",
  );
});

test("lens selection cannot cross device or permission boundaries", () => {
  const d = { channels: [{ id: "a" }, { id: "b" }] };
  assert.equal(selectDeviceChannel(d, "b"), "b");
  assert.equal(selectDeviceChannel(d, "other-device"), "a");
  assert.equal(selectDeviceChannel(d, "other-device", "b"), "b");
  assert.equal(selectDeviceChannel(undefined, "b"), "");
  assert.equal(selectDeviceChannel({ channels: [{ id: "a" }] }, "b"), "a");
});
