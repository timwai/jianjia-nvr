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
  offset = ref(0),
  channel = ref(""),
  day = ref(""),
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
const size = (n: number) => (n / 1048576).toFixed(1) + " MB";
const time = (v: string) =>
  new Date(v).toLocaleString("zh-CN", { hour12: false });
let generation = 0;
async function load() {
  const current = ++generation;
  loading.value = true;
  error.value = "";
  selected.value = [];
  try {
    const params = new URLSearchParams({
      offset: String(offset.value),
      channel: channel.value,
    });
    if (day.value) {
      const from = new Date(day.value + "T00:00:00"),
        to = new Date(from);
      to.setDate(to.getDate() + 1);
      params.set("from", from.toISOString());
      params.set("to", to.toISOString());
    }
    const v = await request(
      "libraries/" + props.library.id + "/files?" + params,
    );
    if (current !== generation) return;
    files.value = v.files;
    total.value = v.total;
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
watch([channel, day], () => {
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
    selected.value = v.failed.filter((id: string) =>
      files.value.some((f) => f.id === id),
    );
    emit("changed");
  } catch (e) {
    error.value = (e as Error).message;
  } finally {
    busy.value = false;
  }
}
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
          <p class="muted">管理已索引的录像副本，可按摄像头和日期筛选。</p>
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
        ><label>录像日期<input type="date" v-model="day" /></label
        ><button :disabled="loading || busy" @click="load">刷新列表</button>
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
          >已选 {{ selected.length }} 项 · 共 {{ total }} 项</span
        ><ConfirmAction
          label="删除所选"
          :title="`删除 ${selected.length} 个录像文件？`"
          message="将从此录像库永久删除选中的视频及索引。其他库的副本保留；若这是唯一副本，录像将无法恢复。"
          :disabled="busy || loading || !selected.length || !library.writable"
          @confirm="remove"
        />
      </div>
      <div v-if="loading" class="empty">正在读取文件…</div>
      <div v-else-if="!files.length" class="empty">
        当前筛选下没有已索引的录像文件，可返回录像库扫描重建索引。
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
            <strong>{{ channelName(f.channel_id) }}</strong><small
              >{{ time(f.start) }} —
              {{
                new Date(f.end).toLocaleTimeString("zh-CN", { hour12: false })
              }}
              · {{ f.codec.toUpperCase() }}</small
            ><code :title="f.key">{{ f.key }}</code>
          </div>
          <div class="file-meta">
            <span>{{ size(f.size) }}</span><small
              :class="f.copies === 1 ? 'danger' : 'muted'"
              >{{ f.copies === 1 ? "唯一副本" : f.copies + " 份副本" }}</small
            >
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
