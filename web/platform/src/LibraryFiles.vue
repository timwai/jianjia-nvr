<script setup lang="ts">
import {
  computed,
  nextTick,
  onBeforeUnmount,
  onMounted,
  ref,
  watch,
} from "vue";
import { API, request } from "./api";
import ConfirmAction from "./ConfirmAction.vue";
type Item = Record<string, any>;
const props = defineProps<{ library: Item; channels: Item[] }>();
const emit = defineEmits<{ close: []; changed: [] }>();
const dialog = ref<HTMLElement>();
const previousFocus = document.activeElement as HTMLElement | null;
const previousOverflow = document.body.style.overflow;
function dismiss() {
  if (!busy.value) emit("close");
}
function keys(event: KeyboardEvent) {
  if (event.key === "Escape") {
    event.preventDefault();
    dismiss();
  }
  if (event.key === "Tab") {
    const items = Array.from(
      dialog.value?.querySelectorAll<HTMLElement>(
        "button:not(:disabled),input:not(:disabled),select:not(:disabled),a[href]",
      ) || [],
    );
    const first = items[0],
      last = items[items.length - 1];
    if (event.shiftKey && document.activeElement === first) {
      event.preventDefault();
      last?.focus();
    } else if (!event.shiftKey && document.activeElement === last) {
      event.preventDefault();
      first?.focus();
    }
  }
}
const files = ref<Item[]>([]),
  selected = ref<string[]>([]),
  total = ref(0),
  totalBytes = ref(0),
  offset = ref(0),
  channel = ref(""),
  fromTime = ref(""),
  toTime = ref(""),
  busy = ref(false),
  loading = ref(false),
  error = ref(""),
  notice = ref("");
const allSelected = computed(
  () =>
    files.value.length > 0 &&
    files.value.every((f) => selected.value.includes(f.id)),
);
const channelName = (id: string) =>
  props.channels.find((c) => c.id === id)?.name || "已移除的摄像头";
function formatBytes(n: number) {
  if (!n || n <= 0) return "0 MB";
  if (n >= 1073741824) return (n / 1073741824).toFixed(2) + " GB";
  return (n / 1048576).toFixed(1) + " MB";
}
const time = (v: string) =>
  new Date(v).toLocaleString("zh-CN", { hour12: false });
function parseLocal(v: string): Date | null {
  if (!v) return null;
  const d = new Date(v);
  return Number.isNaN(d.getTime()) ? null : d;
}
function toLocalInput(d: Date) {
  const pad = (n: number) => String(n).padStart(2, "0");
  return (
    d.getFullYear() +
    "-" +
    pad(d.getMonth() + 1) +
    "-" +
    pad(d.getDate()) +
    "T" +
    pad(d.getHours()) +
    ":" +
    pad(d.getMinutes())
  );
}
const fromDate = computed(() => parseLocal(fromTime.value));
const toDate = computed(() => parseLocal(toTime.value));
const validRange = computed(
  () =>
    Boolean(
      fromDate.value &&
        toDate.value &&
        toDate.value.getTime() > fromDate.value.getTime(),
    ),
);
const invalidRange = computed(
  () =>
    Boolean(
      fromTime.value &&
        toTime.value &&
        (!fromDate.value ||
          !toDate.value ||
          toDate.value.getTime() <= fromDate.value.getTime()),
    ),
);
function applyPreset(kind: "today" | "yesterday" | "week" | "clear") {
  if (kind === "clear") {
    fromTime.value = "";
    toTime.value = "";
    return;
  }
  const now = new Date();
  const startOfToday = new Date(
    now.getFullYear(),
    now.getMonth(),
    now.getDate(),
    0,
    0,
    0,
  );
  if (kind === "today") {
    const endOfToday = new Date(startOfToday);
    endOfToday.setDate(endOfToday.getDate() + 1);
    fromTime.value = toLocalInput(startOfToday);
    toTime.value = toLocalInput(endOfToday);
  } else if (kind === "yesterday") {
    const startOfYesterday = new Date(startOfToday);
    startOfYesterday.setDate(startOfYesterday.getDate() - 1);
    fromTime.value = toLocalInput(startOfYesterday);
    toTime.value = toLocalInput(startOfToday);
  } else if (kind === "week") {
    const weekAgo = new Date(startOfToday);
    weekAgo.setDate(weekAgo.getDate() - 7);
    const endOfToday = new Date(startOfToday);
    endOfToday.setDate(endOfToday.getDate() + 1);
    fromTime.value = toLocalInput(weekAgo);
    toTime.value = toLocalInput(endOfToday);
  }
}
let generation = 0;
async function load() {
  const current = ++generation;
  error.value = "";
  selected.value = [];
  if (invalidRange.value) {
    files.value = [];
    total.value = 0;
    totalBytes.value = 0;
    error.value = "结束时间必须晚于开始时间";
    loading.value = false;
    return;
  }
  loading.value = true;
  try {
    const params = new URLSearchParams({
      offset: String(offset.value),
      channel: channel.value,
    });
    if (fromDate.value) params.set("from", fromDate.value.toISOString());
    if (toDate.value) params.set("to", toDate.value.toISOString());
    const v = await request(
      "libraries/" + props.library.id + "/files?" + params,
    );
    if (current !== generation) return;
    files.value = v.files;
    total.value = v.total;
    totalBytes.value = v.total_bytes || 0;
    if (total.value > 0 && offset.value >= total.value) {
      offset.value = Math.max(0, Math.floor((total.value - 1) / 100) * 100);
      await load();
    }
  } catch (e) {
    if (current === generation) error.value = (e as Error).message;
  } finally {
    if (current === generation) loading.value = false;
  }
}
watch([channel, fromTime, toTime], () => {
  offset.value = 0;
  load();
});
async function remove() {
  busy.value = true;
  error.value = "";
  try {
    const v = await request(
      "libraries/" + props.library.id + "/files",
      "DELETE",
      { ids: selected.value },
    );
    notice.value = v.message;
    await load();
    selected.value = (v.failed || []).filter((id: string) =>
      files.value.some((f) => f.id === id),
    );
    emit("changed");
  } catch (e) {
    error.value = (e as Error).message;
  } finally {
    busy.value = false;
  }
}
async function removeRange() {
  if (!validRange.value || !fromDate.value || !toDate.value) return;
  busy.value = true;
  error.value = "";
  try {
    const v = await request(
      "libraries/" + props.library.id + "/files",
      "DELETE",
      {
        channel: channel.value,
        from: fromDate.value.toISOString(),
        to: toDate.value.toISOString(),
      },
    );
    notice.value =
      v.message +
      (v.freed_bytes > 0 ? `（释放 ${formatBytes(v.freed_bytes)}）` : "");
    offset.value = 0;
    await load();
    emit("changed");
  } catch (e) {
    error.value = (e as Error).message;
  } finally {
    busy.value = false;
  }
}
const rangeSummary = computed(() => {
  if (!fromDate.value || !toDate.value) return "";
  return `${time(fromDate.value.toISOString())} 至 ${time(toDate.value.toISOString())}`;
});
function move(delta: number) {
  offset.value = Math.max(0, offset.value + delta);
  load();
}
onMounted(async () => {
  document.body.style.overflow = "hidden";
  await nextTick();
  dialog.value?.querySelector<HTMLElement>("button")?.focus();
  load();
});
onBeforeUnmount(() => {
  generation++;
  document.body.style.overflow = previousOverflow;
  previousFocus?.focus();
});
</script>
<template>
  <div class="overlay" @click.self="dismiss" @keydown="keys">
    <section
      class="dialog file-manager-dialog"
      ref="dialog"
      role="dialog"
      aria-modal="true"
      :aria-label="library.name + '文件管理'"
    >
      <div class="section-heading">
        <div>
          <h2>{{ library.name }} · 录像文件</h2>
          <p class="muted">
            管理已索引的录像副本，可按摄像头与起止时间范围筛选或批量清理。
          </p>
        </div>
        <button
          aria-label="关闭文件管理"
          :disabled="busy"
          @click="emit('close')"
        >
          关闭
        </button>
      </div>
      <div v-if="error" class="message error" role="alert">{{ error }}</div>
      <div v-if="notice" class="message success" role="status">
        {{ notice }}
      </div>
      <div class="management-toolbar">
        <label
          >摄像头<select v-model="channel">
            <option value="">全部摄像头</option>
            <option v-for="c in channels" :key="c.id" :value="c.id">
              {{ c.name }}
            </option>
          </select></label
        ><label
          >开始时间<input
            type="datetime-local"
            step="60"
            v-model="fromTime" /></label
        ><label
          >结束时间<input
            type="datetime-local"
            step="60"
            v-model="toTime" /></label
        >
        <div class="row-actions">
          <button
            type="button"
            class="text-button"
            :disabled="loading || busy"
            @click="applyPreset('today')"
          >
            今天
          </button>
          <button
            type="button"
            class="text-button"
            :disabled="loading || busy"
            @click="applyPreset('yesterday')"
          >
            昨天
          </button>
          <button
            type="button"
            class="text-button"
            :disabled="loading || busy"
            @click="applyPreset('week')"
          >
            近 7 天
          </button>
          <button
            v-if="fromTime || toTime"
            type="button"
            class="text-button"
            :disabled="loading || busy"
            @click="applyPreset('clear')"
          >
            清空时间
          </button>
          <button :disabled="loading || busy" @click="load">刷新列表</button>
        </div>
      </div>
      <div class="section-heading file-selection">
        <label class="checkbox-label"
          ><input
            type="checkbox"
            :checked="allSelected"
            :disabled="loading || busy || !files.length || !library.writable"
            @change="selected = allSelected ? [] : files.map((f) => f.id)"
          />选择本页</label
        ><span class="muted"
          >已选 {{ selected.length }} 项 · 共 {{ total }} 项（{{
            formatBytes(totalBytes)
          }}）</span
        >
        <div class="row-actions">
          <ConfirmAction
            label="删除所选"
            :title="`删除 ${selected.length} 个录像文件？`"
            message="将从此录像库永久删除选中的视频及索引。其他库的副本保留；若这是唯一副本，录像将无法恢复。"
            :disabled="
              busy || loading || !selected.length || !library.writable
            "
            @confirm="remove"
          />
          <ConfirmAction
            label="清理筛选范围"
            :title="`清理时间范围内的 ${total} 个录像文件？`"
            :message="`将从此录像库永久删除「${channel ? channelName(channel) : '全部摄像头'}」在 ${rangeSummary} 内的全部 ${total} 个录像文件（共 ${formatBytes(totalBytes)}）。其他库的副本保留；若这是唯一副本，录像将无法恢复。`"
            :disabled="
              busy || loading || !validRange || !total || !library.writable
            "
            @confirm="removeRange"
          />
        </div>
      </div>
      <div v-if="loading" class="empty">正在读取文件…</div>
      <div v-else-if="!files.length" class="empty">
        当前筛选下没有已索引的录像文件，可调整起止时间或返回录像库扫描重建索引。
      </div>
      <div v-else class="file-list">
        <div v-for="f in files" :key="f.id" class="management-row file-row">
          <input
            type="checkbox"
            v-model="selected"
            :value="f.id"
            :disabled="busy || !library.writable"
            :aria-label="
              '选择 ' + channelName(f.channel_id) + ' ' + time(f.start)
            "
          />
          <div class="management-detail">
            <strong>{{ channelName(f.channel_id) }}</strong
            ><small
              >{{ time(f.start) }} —
              {{
                new Date(f.end).toLocaleTimeString("zh-CN", { hour12: false })
              }}
              · {{ f.codec.toUpperCase() }}</small
            ><code :title="f.key">{{ f.key }}</code>
          </div>
          <div class="file-meta">
            <span>{{ formatBytes(f.size) }}</span
            ><small :class="f.copies === 1 ? 'danger' : 'muted'">{{
              f.copies === 1 ? "唯一副本" : f.copies + " 份副本"
            }}</small>
          </div>
          <a class="button-link" :href="API + 'media/' + f.id + '/original'"
            >下载</a
          >
        </div>
      </div>
      <div class="pagination">
        <button :disabled="!offset || loading || busy" @click="move(-100)">
          上一页</button
        ><span class="muted"
          >{{ total ? offset + 1 : 0 }}–{{ Math.min(offset + 100, total) }} /
          {{ total }}</span
        ><button
          :disabled="offset + 100 >= total || loading || busy"
          @click="move(100)"
        >
          下一页
        </button>
      </div>
    </section>
  </div>
</template>
