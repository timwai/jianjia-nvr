<script setup lang="ts">
import { onMounted, ref } from "vue";
import { request } from "./api";
import ConfirmAction from "./ConfirmAction.vue";
type Item = Record<string, any>;
const emit = defineEmits<{ changed: [] }>();
const groups = ref<Item[]>([]),
  busy = ref(false),
  error = ref(""),
  notice = ref("");
const names: Item = {
  cache: ["原画下载缓存", "从对象存储读取录像时生成，可重新下载。"],
  replay: ["兼容回放缓存", "回放时生成的 MP4 和 HLS 画面，清除后可重新生成。"],
  export: ["录像导出缓存", "导出的临时视频，清除后对应下载链接会失效。"],
  recovery: [
    "恢复包与预览缓存",
    "本机生成的恢复包及上传的恢复预览，已备份到库内的文件保留。",
  ],
  stage: ["录像暂存", "正在录像及待归档的源文件由系统管理，避免清除唯一副本。"],
};
const bytes = (n: number) =>
  n >= 1073741824
    ? (n / 1073741824).toFixed(1) + " GB"
    : (n / 1048576).toFixed(1) + " MB";
async function load() {
  try {
    groups.value = await request("cache");
  } catch (e) {
    error.value = (e as Error).message;
  }
}
async function clear(id: string) {
  busy.value = true;
  error.value = "";
  notice.value = "";
  try {
    const v = await request("cache/" + id, "DELETE");
    notice.value = "已释放 " + bytes(v.freed_bytes);
    await load();
    emit("changed");
  } catch (e) {
    error.value = (e as Error).message;
  } finally {
    busy.value = false;
  }
}
onMounted(load);
</script>
<template>
  <section class="panel padded">
    <div class="section-heading">
      <div>
        <h2>缓存与本地暂存</h2>
        <p class="muted">按用途清理临时数据，录像库中的原始文件保持可用。</p>
      </div>
      <ConfirmAction
        label="清除可清理缓存"
        title="清除本地缓存？"
        message="请先停止正在进行的回放、导出和备份任务。将清除回放、下载、导出、恢复包和预览缓存；正在录像和待归档的唯一副本会保留。"
        :disabled="busy"
        @confirm="clear('all')"
      />
    </div>
    <div v-if="error" class="message error" role="alert">{{ error }}</div>
    <div v-if="notice" class="message success" role="status">{{ notice }}</div>
    <div v-for="g in groups" :key="g.id" class="management-row">
      <div class="management-detail">
        <strong>{{ names[g.id][0] }}</strong
        ><small>{{ names[g.id][1] }}</small>
      </div>
      <span class="muted">{{ bytes(g.bytes) }} · {{ g.files }} 个文件</span
      ><span v-if="g.protected" class="badge neutral">系统管理</span
      ><ConfirmAction
        v-else
        label="清除"
        :title="'清除' + names[g.id][0] + '？'"
        :message="names[g.id][1] + ' 请先停止相关任务和回放。'"
        :disabled="busy || !g.files"
        @confirm="clear(g.id)"
      />
    </div>
  </section>
</template>
