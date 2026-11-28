<script setup lang="ts">
import { computed, ref, watch } from "vue";
import { API, request } from "./api";
import ConfirmAction from "./ConfirmAction.vue";
import Icon from "./Icon.vue";
type Item = Record<string, any>;
const props = defineProps<{
  jobs: Item[];
  channels: Item[];
  libraries: Item[];
}>();
const emit = defineEmits<{ changed: [] }>();
const kind = ref(""),
  state = ref(""),
  busy = ref(false),
  error = ref(""),
  notice = ref(""),
  limit = ref(50);
const kinds: Item = {
  copy: "录像备份",
  snapshot: "配置与索引备份",
  ingest: "分片归档",
  replay: "兼容回放",
  export: "录像导出",
  reindex: "索引重建",
};
const states: Item = {
  queued: "等待中",
  running: "进行中",
  completed: "已完成",
  cancelled: "已停止",
  stopping: "正在停止",
  failed: "失败",
  interrupted: "已中断",
  expired: "已过期",
};
const terminal = (j: Item) =>
  !["queued", "running", "stopping"].includes(j.state);
const filtered = computed(() =>
  [...props.jobs]
    .filter(
      (j) =>
        (!kind.value || j.kind === kind.value) &&
        (!state.value || j.state === state.value),
    )
    .sort((a, b) => +new Date(b.created) - +new Date(a.created)),
);
watch([kind, state], () => (limit.value = 50));
const channel = (id: string) =>
  props.channels.find((c) => c.id === id)?.name || id;
const library = (id: string) =>
  props.libraries.find((l) => l.id === id)?.name || id;
const tone = (j: Item) =>
  j.state === "completed"
    ? "green"
    : ["failed", "interrupted"].includes(j.state)
      ? "red"
      : ["running", "queued"].includes(j.state)
        ? "amber"
        : "neutral";
async function action(route: string, method: string) {
  if (busy.value) return;
  busy.value = true;
  error.value = "";
  notice.value = "";
  try {
    const v = await request(route, method, method === "POST" ? {} : undefined);
    notice.value =
      method === "DELETE"
        ? `已清除 ${v.deleted} 条记录${v.skipped ? `，保留 ${v.skipped} 条进行中或受保护记录` : ""}`
        : "操作已提交";
    emit("changed");
  } catch (e) {
    error.value = (e as Error).message;
  } finally {
    busy.value = false;
  }
}
function clear() {
  const params = new URLSearchParams();
  if (kind.value) params.set("kind", kind.value);
  if (state.value) params.set("state", state.value);
  action("jobs?" + params, "DELETE");
}
</script>
<template>
  <div v-if="error" class="message error" role="alert">{{ error }}</div>
  <div v-if="notice" class="message success" role="status">{{ notice }}</div>
  <section class="panel filter-panel management-toolbar">
    <label
      >任务分类<select v-model="kind">
        <option value="">全部任务</option>
        <option v-for="(name, id) in kinds" :key="id" :value="id">
          {{ name }}
        </option>
      </select></label
    ><label
      >任务状态<select v-model="state">
        <option value="">全部状态</option>
        <option v-for="(name, id) in states" :key="id" :value="id">
          {{ name }}
        </option>
      </select></label
    ><span class="muted">共 {{ filtered.length }} 条</span
    ><ConfirmAction
      label="清除记录"
      title="清除当前筛选下的任务记录？"
      message="仅清除已结束的任务记录。正在进行的任务和未归档分片记录会保留，录像库里的文件不会删除。"
      :disabled="busy || !filtered.some(terminal)"
      @confirm="clear"
    />
  </section>
  <section class="panel">
    <div v-if="!filtered.length" class="empty">当前分类没有任务记录</div>
    <div
      v-for="j in filtered.slice(0, limit)"
      :key="j.id"
      class="job-row management-job"
    >
      <div class="job-icon">
        <Icon
          :name="
            j.kind === 'copy'
              ? 'backups'
              : j.kind === 'snapshot'
                ? 'archive'
                : 'recordings'
          "
        />
      </div>
      <div class="job-description">
        <strong>{{ kinds[j.kind] || j.kind }}</strong><small
          >{{ j.channel_id ? channel(j.channel_id) + " · " : ""
          }}{{ new Date(j.created).toLocaleString("zh-CN", { hour12: false })
          }}{{ j.target ? " · " + library(j.target) : "" }}</small
        >
        <p v-if="j.error" class="error-text">{{ j.error }}</p>
        <progress
          v-if="j.state === 'running'"
          :value="j.progress"
          max="100"
          :aria-label="`${kinds[j.kind]}进度`"
        ></progress>
      </div>
      <span :class="['badge', tone(j)]"
        >{{ states[j.state] || j.state
        }}{{ j.state === "running" ? " " + j.progress + "%" : "" }}</span
      >
      <div class="row-actions">
        <ConfirmAction
          v-if="['queued', 'running'].includes(j.state) && j.kind !== 'ingest'"
          label="停止"
          title="停止此任务？"
          message="停止当前任务，已写入录像库的副本会保留。自动备份策略仍会按原计划调度。"
          :danger="false"
          :disabled="busy"
          @confirm="action('jobs/' + j.id + '/stop', 'POST')"
        /><button
          v-if="['failed', 'interrupted'].includes(j.state)"
          :disabled="busy"
          @click="action('jobs/' + j.id + '/retry', 'POST')"
        >
          重试</button
        ><a
          v-if="
            j.state === 'completed' &&
            ['snapshot', 'export', 'replay'].includes(j.kind)
          "
          :href="API + 'jobs/' + j.id + '/file?download=1'"
          class="button-link"
          >下载</a
        ><ConfirmAction
          v-if="terminal(j) && (j.kind !== 'ingest' || j.state === 'completed')"
          label="删除"
          title="删除此任务记录？"
          message="仅删除任务记录，录像库中的原始录像和备份副本会保留；临时数据可在设置中清理。"
          :disabled="busy"
          @confirm="action('jobs/' + j.id, 'DELETE')"
        />
      </div>
    </div>
  </section>
  <div v-if="filtered.length > limit" class="pagination">
    <button @click="limit += 50">显示更多</button>
  </div>
</template>
