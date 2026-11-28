<script setup lang="ts">
import { onMounted, onBeforeUnmount, ref } from "vue";
import { request } from "./api";
const props = defineProps<{ channel: string }>();
const ready = ref(false),
  supported = ref(false),
  supportsPresets = ref(false),
  sharedPanTilt = ref(false),
  busy = ref(false),
  loadingPresets = ref(false);
const message = ref(""),
  error = ref(""),
  presets = ref<{ id: number; name: string }[]>([]),
  selected = ref<number | null>(null),
  presetsLoaded = ref(false);
let disposed = false;
let commandEpoch = 0;
let timer: ReturnType<typeof setInterval>;
const endpoint = () => "channels/" + props.channel;
async function refresh() {
  try {
    const state = await request(endpoint() + "/controls");
    if (disposed) return;
    ready.value = state.ready;
    supported.value = state.supported;
    supportsPresets.value = state.presets;
    sharedPanTilt.value = state.shared_pan_tilt;
  } catch (e) {
    if (!disposed) {
      ready.value = false;
      error.value = e instanceof Error ? e.message : "无法读取控制状态";
    }
  }
}
async function loadPresets() {
  if (loadingPresets.value) return;
  loadingPresets.value = true;
  error.value = "";
  try {
    const state = await request(endpoint() + "/presets");
    if (disposed) return;
    presets.value = state.presets;
    presetsLoaded.value = true;
    if (!presets.value.some((p) => p.id === selected.value))
      selected.value = presets.value[0]?.id ?? null;
  } catch (e) {
    if (!disposed)
      error.value = e instanceof Error ? e.message : "常看位置读取失败";
  } finally {
    if (!disposed) loadingPresets.value = false;
  }
}
async function send(operation: string) {
  if (busy.value && operation !== "stop") return;
  const epoch = ++commandEpoch;
  if (operation !== "stop") busy.value = true;
  error.value = "";
  message.value = "";
  try {
    const result = await request(endpoint() + "/controls", "POST", {
      operation,
      duration_ms: 250,
      preset_id: operation === "preset" ? selected.value : undefined,
    });
    if (!disposed && epoch === commandEpoch)
      message.value = result.sent ? "指令已发送" : "当前没有可停止的云台连接";
  } catch (e) {
    if (!disposed && epoch === commandEpoch)
      error.value = e instanceof Error ? e.message : "控制失败，请重试";
  } finally {
    if (!disposed) {
      if (operation !== "stop") busy.value = false;
      refresh();
    }
  }
}
onMounted(() => {
  refresh();
  timer = setInterval(refresh, 4000);
});
onBeforeUnmount(() => {
  disposed = true;
  clearInterval(timer);
});
</script>

<template>
  <section v-if="supported" class="camera-controls" aria-label="摄像头云台控制">
    <div class="control-title">
      <strong>云台控制</strong
      ><span>{{ ready ? "控制连接就绪" : "请先打开实时画面" }}</span>
    </div>
    <p class="muted">轻点方向键小幅转动，每次移动结束会发送停止命令。</p>
    <p v-if="sharedPanTilt" class="muted">两个画面共用一个云台控制；方向键仅转动云台镜头，固定镜头不移动。</p>
    <div class="control-pad" aria-label="云台方向">
      <button
        class="control-up"
        :disabled="!supported || !ready || busy"
        aria-label="云台向上"
        @click="send('up')"
      >
        ↑
      </button>
      <button
        class="control-left"
        :disabled="!supported || !ready || busy"
        aria-label="云台向左"
        @click="send('left')"
      >
        ←
      </button>
      <button
        class="control-stop"
        :disabled="!supported"
        aria-label="停止云台"
        @click="send('stop')"
      >
        停止
      </button>
      <button
        class="control-right"
        :disabled="!supported || !ready || busy"
        aria-label="云台向右"
        @click="send('right')"
      >
        →
      </button>
      <button
        class="control-down"
        :disabled="!supported || !ready || busy"
        aria-label="云台向下"
        @click="send('down')"
      >
        ↓
      </button>
    </div>
    <div v-if="supportsPresets" class="preset-controls">
      <button :disabled="loadingPresets" @click="loadPresets()">
        {{
          loadingPresets
            ? "读取中…"
            : presetsLoaded
              ? "刷新常看位置"
              : "读取常看位置"
        }}
      </button>
      <template v-if="presets.length">
        <label
          >常看位置<select v-model="selected">
            <option v-for="p in presets" :key="p.id" :value="p.id">
              {{ p.name }}
            </option>
          </select></label
        >
        <button
          :disabled="!ready || busy || selected === null"
          @click="send('preset')"
        >
          转到此位置
        </button>
      </template>
      <span v-else-if="presetsLoaded" class="muted"
        >尚无常看位置，可先在米家中添加。</span
      >
    </div>
    <p v-else class="muted">此型号未提供常看位置接口，可使用方向键调整画面。</p>
    <p v-if="error" class="message error" role="alert">{{ error }}</p>
    <p v-else-if="message" class="muted" role="status">{{ message }}</p>
  </section>
</template>

<style scoped>
.camera-controls {
  padding: 18px 22px;
  border-top: 1px solid var(--jj-border);
}
.control-title {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  font-size: 0.85rem;
}
.control-title span,
.camera-controls p,
.preset-controls {
  font-size: 0.75rem;
}
.control-title span {
  color: var(--jj-text-muted);
}
.camera-controls p {
  margin: 10px 0;
}
.control-pad {
  display: grid;
  grid-template-columns: repeat(3, 48px);
  grid-template-rows: repeat(3, 42px);
  gap: 6px;
  margin: 16px 0;
}
.control-pad button {
  font-size: 1.2rem;
  padding: 0;
}
.control-up {
  grid-area: 1/2;
}
.control-left {
  grid-area: 2/1;
}
.control-stop {
  grid-area: 2/2;
  font-size: 0.75rem !important;
}
.control-right {
  grid-area: 2/3;
}
.control-down {
  grid-area: 3/2;
}
.preset-controls {
  display: flex;
  align-items: center;
  gap: 10px;
  flex-wrap: wrap;
}
.preset-controls label {
  display: flex;
  align-items: center;
  gap: 8px;
}
.preset-controls select {
  max-width: 180px;
}
</style>
