<script setup lang="ts">
import { computed } from "vue";
import Player from "./Player.vue";
import CameraControls from "./CameraControls.vue";
import DevicePrivacy from "./DevicePrivacy.vue";
import Icon from "./Icon.vue";
import { type Device } from "./devices";
type Item = Record<string, any>;
const props = defineProps<{
  device: Device;
  channel: string;
  section: string;
  policies: Item[];
  health: Item[];
  libraries: Item[];
  busy: boolean;
}>();
defineEmits<{ save: [channel: Item, changes: Item] }>();
const policy = (id: string) => props.policies.find((p) => p.id === id) || {};
const healthFor = (id: string) => props.health.find((h) => h.id === id) || {};
const fmtTime = (date?: string) =>
  !date || date.startsWith("0001")
    ? "尚无记录"
    : new Date(date).toLocaleString("zh-CN", {
        year: "numeric",
        month: "2-digit",
        day: "2-digit",
        hour: "2-digit",
        minute: "2-digit",
        second: "2-digit",
        hour12: false,
      });
const connectionDescription = computed(() => {
  const routes = new Set(props.device.channels.flatMap((c) =>
    [...Object.values(c.routes || {}), c.transport],
  ));
  return routes.has("lan") && routes.has("relay")
    ? "局域网优先 · 中继备用"
    : routes.has("lan") ? "局域网直连"
    : routes.has("relay") ? "中继连接" : "自动匹配连接";
});
</script>
<template>
  <div v-if="section === 'controls'" class="device-control-grid">
    <section class="panel live-card device-control-stage">
      <div class="section-heading">
        <div>
          <h2>操作预览</h2>
          <span class="muted">自动匹配连接 · 默认静音</span>
        </div>
        <span class="badge neutral">实时联动</span>
      </div>
      <div class="live-screen">
        <Player :key="channel" :channel="channel" />
      </div>
      <CameraControls :key="'controls-' + channel" :channel="channel" />
      <p class="device-operation-note muted">
        支持的云台方向与常看位置会直接显示在画面下方；固定镜头不展示转动按钮。
      </p>
    </section>
    <div class="device-control-side">
      <section class="panel padded device-side-card">
        <div class="device-side-head">
          <span class="device-side-icon"><Icon name="eyeOff" /></span>
          <div>
            <h2>镜头与物理遮蔽</h2>
            <p class="muted">
              {{
                device.model === "chuangmi.camera.81ac1"
                  ? "支持机械遮蔽，中断画面与录像并在解除后自动恢复。"
                  : "当前型号暂未开放机械物理遮蔽控制。"
              }}
            </p>
          </div>
        </div>
        <DevicePrivacy
          v-if="device.model === 'chuangmi.camera.81ac1'"
          :key="channel"
          :channel="channel"
        />
      </section>
      <section class="panel padded device-side-card">
        <div class="device-side-head">
          <span class="device-side-icon"><Icon name="shieldCheck" /></span>
          <div>
            <h2>设备能力说明</h2>
            <p class="muted">{{ device.model || "小米摄像头" }}</p>
          </div>
        </div>
        <ul class="device-spec-list">
          <li>
            <span>连接线路</span>
            <strong>{{ connectionDescription }}</strong>
          </li>
          <li>
            <span>镜头配置</span>
            <strong>{{
              device.channels.length > 1
                ? `${device.channels.length} 个独立通道（共用设备）`
                : "单镜头通道"
            }}</strong>
          </li>
        </ul>
      </section>
    </div>
  </div>
  <div v-else class="device-recording-settings">
    <section
      v-for="c in device.channels.filter((c) => c.id === channel)"
      :key="c.id"
      class="panel padded device-setting-card"
    >
      <div class="section-heading">
        <div>
          <h2>{{ c.name }}</h2>
          <p class="muted">连接自动匹配，按系统分片周期原始封装为 MKV。</p>
        </div>
        <span :class="['badge', policy(c.id).enabled ? 'green' : 'neutral']">{{
          policy(c.id).enabled ? "持续录像已开启" : "录像已暂停"
        }}</span>
      </div>
      <div class="device-policy-actions">
        <label
          >目标录像库<select
            :value="policy(c.id).library_id"
            :disabled="busy"
            @change="
              $emit('save', c, {
                library_id: ($event.target as HTMLSelectElement).value,
              })
            "
          >
            <option
              v-for="l in libraries.filter((l) => l.writable)"
              :key="l.id"
              :value="l.id"
            >
              {{ l.name }}
            </option>
          </select></label
        >
        <button
          :class="policy(c.id).enabled ? '' : 'primary'"
          :disabled="busy"
          @click="$emit('save', c, { enabled: !policy(c.id).enabled })"
        >
          {{ policy(c.id).enabled ? "暂停录像" : "开启持续录像" }}
        </button>
      </div>
      <div class="device-health-metrics">
        <div class="device-health-metric">
          <small>当前状态</small>
          <strong>{{ healthFor(c.id).reason || "正在读取健康状态" }}</strong>
        </div>
        <div class="device-health-metric">
          <small>最后完成分片</small>
          <strong>{{ fmtTime(healthFor(c.id).last_segment) }}</strong>
        </div>
        <div class="device-health-metric">
          <small>抽样解码</small>
          <strong>{{
            healthFor(c.id).decode_result === "passed"
              ? "通过"
              : healthFor(c.id).decode_result || "尚未检测"
          }}</strong>
        </div>
      </div>
    </section>
  </div>
</template>
