<script setup lang="ts">
import { onMounted, onBeforeUnmount, ref } from "vue";
import { request } from "./api";
import Icon from "./Icon.vue";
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
    <div class="control-heading">
      <strong>云台控制</strong>
      <span :class="['control-status', { ready }]">
        <span class="status-dot" aria-hidden="true"></span>
        {{ busy ? "正在调整" : ready ? "连接就绪" : "等待画面连接" }}
      </span>
    </div>
    <div class="control-body">
      <div class="control-pad" role="group" aria-label="云台方向">
        <button
          class="direction control-up"
          :disabled="!ready || busy"
          aria-label="云台向上"
          title="向上微调"
          @click="send('up')"
        >
          <Icon name="chevronUp" />
        </button>
        <button
          class="direction control-left"
          :disabled="!ready || busy"
          aria-label="云台向左"
          title="向左微调"
          @click="send('left')"
        >
          <Icon name="chevronUp" />
        </button>
        <button
          class="control-stop"
          aria-label="停止云台"
          title="停止云台"
          @click="send('stop')"
        >
          <Icon name="stop" /><span>停止</span>
        </button>
        <button
          class="direction control-right"
          :disabled="!ready || busy"
          aria-label="云台向右"
          title="向右微调"
          @click="send('right')"
        >
          <Icon name="chevronUp" />
        </button>
        <button
          class="direction control-down"
          :disabled="!ready || busy"
          aria-label="云台向下"
          title="向下微调"
          @click="send('down')"
        >
          <Icon name="chevronUp" />
        </button>
      </div>
      <div v-if="supportsPresets" class="preset-panel">
        <div class="preset-heading">
          <span><Icon name="bookmark" />常看位置</span>
          <button
            v-if="presetsLoaded"
            :class="['preset-refresh', { spinning: loadingPresets }]"
            :disabled="loadingPresets"
            aria-label="刷新常看位置"
            title="刷新常看位置"
            @click="loadPresets()"
          >
            <Icon name="refresh" />
          </button>
        </div>
        <template v-if="presets.length">
          <div class="preset-picker">
            <select
              v-model="selected"
              aria-label="常看位置"
              :disabled="loadingPresets"
            >
              <option v-for="p in presets" :key="p.id" :value="p.id">
                {{ p.name }}
              </option>
            </select>
            <button
              class="preset-go"
              :disabled="!ready || busy || loadingPresets || selected === null"
              aria-label="转到此位置"
              @click="send('preset')"
            >
              前往<Icon name="chevronUp" />
            </button>
          </div>
          <p class="preset-caption">一键回到熟悉的视角</p>
        </template>
        <div v-else-if="presetsLoaded" class="preset-empty">
          <p>暂无常看位置</p>
          <span>在米家中添加后刷新</span>
        </div>
        <template v-else>
          <button
            class="preset-load"
            :disabled="loadingPresets"
            @click="loadPresets()"
          >
            <Icon :class="{ spinning: loadingPresets }" name="refresh" />
            {{ loadingPresets ? "读取中…" : "读取常看位置" }}
          </button>
          <p class="preset-caption">同步米家中保存的位置</p>
        </template>
      </div>
      <div v-else class="direction-guide">
        <strong>轻点，调整视角</strong>
        <p>点按方向键微调视角，移动结束后自动停止。</p>
      </div>
    </div>
    <p v-if="error" class="control-feedback error" role="alert">
      <Icon name="alertTriangle" />{{ error }}
    </p>
    <p v-else class="control-feedback" role="status">
      <Icon v-if="message" name="check" />
      {{
        message || (sharedPanTilt ? "双镜头共用云台" : "点按微调 · 自动停止")
      }}
      <span v-if="sharedPanTilt">· 固定镜头不转动</span>
    </p>
  </section>
</template>

<style scoped>
.camera-controls {
  padding: 16px 20px 12px;
  border-top: 1px solid var(--jj-border);
  container: camera-controls / inline-size;
}
.control-heading,
.preset-heading {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
}
.control-heading > strong {
  font-size: 0.8125rem;
  font-weight: 600;
}
.control-status {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  color: var(--jj-text-muted);
  font-size: 0.6875rem;
}
.control-status.ready {
  color: var(--jj-green-text);
}
.status-dot {
  width: 5px;
  height: 5px;
  border-radius: 50%;
  background: currentColor;
}
.control-body {
  display: grid;
  grid-template-columns: 132px minmax(0, 1fr);
  align-items: center;
  gap: 24px;
  margin-top: 14px;
}
.control-pad {
  display: grid;
  grid-template: repeat(3, 44px) / repeat(3, 44px);
  width: 132px;
  height: 132px;
  border-radius: 50%;
  background: var(--jj-surface-muted);
  box-shadow: inset 0 0 0 1px var(--jj-border);
}
.control-pad button {
  display: flex;
  align-items: center;
  justify-content: center;
  width: 44px;
  height: 44px;
  border: 0;
  padding: 0;
  border-radius: 50%;
  background: transparent;
  color: var(--jj-text-secondary);
  transition:
    background 0.15s,
    color 0.15s,
    transform 0.15s;
}
.control-pad button:hover:not(:disabled) {
  color: var(--jj-primary-text);
  background: var(--jj-primary-soft);
}
.control-pad button:active:not(:disabled) {
  transform: scale(0.92);
}
.control-pad button:disabled {
  cursor: default;
  opacity: 0.35;
}
.control-pad .control-stop {
  flex-direction: column;
  gap: 2px;
  background: var(--jj-surface);
  color: var(--jj-primary-text);
  box-shadow:
    var(--jj-shadow-sm),
    inset 0 0 0 1px var(--jj-border);
  font-size: 0.625rem;
}
.control-stop :deep(svg) {
  width: 12px;
  height: 12px;
}
.control-up {
  grid-area: 1/2;
}
.control-left {
  grid-area: 2/1;
}
.control-stop {
  grid-area: 2/2;
}
.control-right {
  grid-area: 2/3;
}
.control-down {
  grid-area: 3/2;
}
.control-left :deep(svg) {
  transform: rotate(-90deg);
}
.control-right :deep(svg),
.preset-go :deep(svg) {
  transform: rotate(90deg);
}
.control-down :deep(svg) {
  transform: rotate(180deg);
}
.preset-panel {
  min-width: 0;
}
.preset-heading {
  height: 32px;
  margin-bottom: 8px;
  color: var(--jj-text-secondary);
  font-size: 0.75rem;
}
.preset-heading > span {
  display: flex;
  align-items: center;
  gap: 6px;
}
.preset-refresh {
  display: grid;
  place-items: center;
  width: 44px;
  height: 44px;
  margin-right: -12px;
  padding: 0;
  border: 0;
  border-radius: 50%;
  background: transparent;
  color: var(--jj-text-muted);
}
.preset-refresh:hover:not(:disabled) {
  color: var(--jj-primary-text);
  background: var(--jj-primary-soft);
}
.preset-refresh:disabled {
  cursor: default;
}
.preset-picker {
  display: grid;
  grid-template-columns: minmax(0, 1fr) auto;
  gap: 8px;
}
.preset-picker select {
  width: 100%;
  min-width: 0;
  height: 44px;
  min-height: 44px;
  padding: 8px 32px 8px 12px;
  border: 1px solid var(--jj-border-strong);
  border-radius: 10px;
  background-color: var(--jj-surface);
  color: var(--jj-text);
  font-size: 0.75rem;
  line-height: 1.4;
  text-overflow: ellipsis;
}
.preset-go,
.preset-load {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  gap: 6px;
  height: 44px;
  min-height: 44px;
  padding: 8px 12px;
  border-radius: 10px;
  font-size: 0.75rem;
}
.preset-go {
  border-color: transparent;
  background: var(--jj-primary-soft);
  color: var(--jj-primary-text);
}
.preset-go:hover:not(:disabled) {
  background: var(--jj-primary);
  color: white;
  border-color: transparent;
}
.preset-go :deep(svg) {
  width: 13px;
  height: 13px;
}
.preset-load {
  width: 100%;
  border-style: dashed;
  color: var(--jj-text-secondary);
}
.preset-caption,
.preset-empty > span {
  margin-top: 8px;
  color: var(--jj-text-muted);
  font-size: 0.6875rem;
  line-height: 1.6;
}
.preset-empty > p {
  color: var(--jj-text-secondary);
  font-size: 0.75rem;
}
.preset-empty > span {
  display: block;
  margin-top: 5px;
}
.direction-guide > strong {
  color: var(--jj-text-secondary);
  font-size: 0.8125rem;
  font-weight: 500;
}
.direction-guide > p {
  margin-top: 8px;
  color: var(--jj-text-muted);
  font-size: 0.6875rem;
  line-height: 1.8;
}
.control-feedback {
  display: flex;
  align-items: flex-start;
  gap: 5px;
  min-height: 18px;
  margin-top: 10px;
  color: var(--jj-text-muted);
  font-size: 0.6875rem;
  line-height: 1.6;
  overflow-wrap: anywhere;
}
.control-feedback.error {
  color: var(--jj-red-text);
}
.control-feedback :deep(svg) {
  flex-shrink: 0;
  width: 13px;
  height: 13px;
  margin-top: 2px;
}
.spinning :deep(svg) {
  animation: control-spin 1s linear infinite;
}
@keyframes control-spin {
  to {
    transform: rotate(360deg);
  }
}
@container camera-controls (max-width: 320px) {
  .control-body {
    gap: 16px;
  }
  .preset-picker {
    grid-template-columns: minmax(0, 1fr);
  }
  .preset-go {
    padding: 8px 10px;
  }
  .preset-caption {
    display: none;
  }
}
@media (prefers-reduced-motion: reduce) {
  .control-pad button {
    transition: none;
  }
  .spinning :deep(svg) {
    animation: none;
  }
}
</style>
