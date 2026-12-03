import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import test from "node:test";
import vm from "node:vm";
import ts from "typescript";
import { compileScript, parse } from "@vue/compiler-sfc";
import * as Vue from "vue";

function transpile(source) {
  return ts.transpileModule(source, {
    compilerOptions: {
      module: ts.ModuleKind.CommonJS,
      target: ts.ScriptTarget.ES2022,
    },
  }).outputText;
}

const { descriptor } = parse(
  readFileSync(new URL("../src/LibraryFiles.vue", import.meta.url), "utf8"),
);
const compiled = transpile(
  compileScript(descriptor, { id: "library-files-test" }).content,
);

function mountLibraryFiles(request, writable = true) {
  const exports = {};
  const emitted = [];
  vm.runInNewContext(compiled, {
    exports,
    URLSearchParams,
    Date,
    document: { activeElement: null, body: { style: { overflow: "" } } },
    require(name) {
      if (name === "vue")
        return { ...Vue, onMounted() {}, onBeforeUnmount() {} };
      if (name === "./api") return { API: "/api/platform/", request };
      if (name === "./ConfirmAction.vue") return {};
      return {};
    },
  });
  const vmState = exports.default.setup(
    {
      library: { id: "local", name: "日常录像库", writable },
      channels: [{ id: "cam-1", name: "客厅" }],
    },
    {
      expose() {},
      emit: (ev) => emitted.push(ev),
    },
  );
  return { vmState, emitted };
}

test("LibraryFiles filters by time range and deletes matching range", async () => {
  const calls = [];
  const { vmState, emitted } = mountLibraryFiles((path, method = "GET", body) => {
    calls.push({ path, method, body });
    if (method === "DELETE") {
      return Promise.resolve({
        deleted: ["loc-1", "loc-2"],
        deleted_count: 2,
        freed_bytes: 20971520,
        failed: [],
        message: "已删除 2 个文件，失败 0 个",
      });
    }
    return Promise.resolve({
      files: [
        {
          id: "loc-1",
          key: "recordings/客厅_cam-1/2026-12-03/14/20261203_140000-140100_s1.mkv",
          size: 10485760,
          channel_id: "cam-1",
          start: "2026-12-03T06:00:00Z",
          end: "2026-12-03T06:01:00Z",
          codec: "hevc",
          copies: 1,
        },
      ],
      total: 2,
      total_bytes: 20971520,
      offset: 0,
      limit: 100,
    });
  });

  vmState.channel.value = "cam-1";
  vmState.fromTime.value = "2026-12-03T14:00";
  vmState.toTime.value = "2026-12-03T15:00";
  await Vue.nextTick();
  await new Promise(setImmediate);

  assert.equal(vmState.validRange.value, true);
  assert.equal(vmState.total.value, 2);
  assert.equal(vmState.totalBytes.value, 20971520);

  await vmState.removeRange();
  const delCall = calls.find((c) => c.method === "DELETE");
  assert.ok(delCall, "expected DELETE range call");
  assert.equal(delCall.path, "libraries/local/files");
  assert.equal(delCall.body.channel, "cam-1");
  assert.equal(
    delCall.body.from,
    new Date("2026-12-03T14:00").toISOString(),
  );
  assert.equal(delCall.body.to, new Date("2026-12-03T15:00").toISOString());
  assert.ok(emitted.includes("changed"));
  assert.match(vmState.notice.value, /释放 20\.0 MB/);
});

test("LibraryFiles rejects inverted time ranges before querying backend", async () => {
  const calls = [];
  const { vmState } = mountLibraryFiles((path) => {
    calls.push(path);
    return Promise.resolve({ files: [], total: 0, total_bytes: 0 });
  });
  vmState.fromTime.value = "2026-12-03T16:00";
  vmState.toTime.value = "2026-12-03T15:00";
  await Vue.nextTick();
  await new Promise(setImmediate);
  assert.equal(vmState.validRange.value, false);
  assert.equal(vmState.invalidRange.value, true);
  assert.equal(vmState.error.value, "结束时间必须晚于开始时间");
  assert.equal(calls.length, 0);
});
