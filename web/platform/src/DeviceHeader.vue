<script setup lang="ts">
import { computed } from "vue";
import Icon from "./Icon.vue";
import {
  deviceHash,
  deviceHealthSummary,
  type Device,
  type DeviceRoute,
  type DeviceSection,
} from "./devices";
const props = defineProps<{
  device: Device;
  route: DeviceRoute;
  role: string;
  channel: string;
  health: Record<string, any>[];
}>();
defineEmits<{ back: []; channel: [id: string] }>();
const sections = computed<[DeviceSection, string, string][]>(() => {
  const items: [DeviceSection, string, string][] = [["live", "实时", "live"]];
  if (props.role === "admin" || props.role === "member")
    items.push(["recordings", "回放", "recordings"]);
  if (props.role === "admin")
    items.push(
      ["controls", "控制", "sliders"],
      ["settings", "录像设置", "shieldCheck"],
    );
  return items;
});
const channelState = (id: string) =>
  props.health.find((h) => h.id === id)?.state || "unknown";
const summary = computed(() =>
  deviceHealthSummary(props.device.channels, props.health),
);
</script>
<template>
  <section class="device-heading panel" aria-label="设备详情">
    <div class="device-heading-bar">
      <div class="device-heading-left">
        <button
          class="device-back-btn"
          aria-label="返回设备列表"
          @click="$emit('back')"
        >
          <Icon name="arrowLeft" /><span>设备</span>
        </button>
        <div class="device-heading-identity">
          <div class="device-heading-title-row">
            <h1>{{ device.name }}</h1>
            <span :class="['badge', summary.tone]">{{ summary.label }}</span>
          </div>
          <p class="muted">
            {{ device.model || "小米摄像头" }} ·
            {{ device.channels.length }} 个可访问镜头
          </p>
        </div>
      </div>
      <nav class="device-page-tabs" aria-label="设备功能">
        <a
          v-for="s in sections"
          :key="s[0]"
          :href="deviceHash(device.id, s[0], channel)"
          :class="{ selected: route.section === s[0] }"
          :aria-current="route.section === s[0] ? 'page' : undefined"
          ><Icon :name="s[2]" /><span>{{ s[1] }}</span></a
        >
      </nav>
    </div>
    <div
      v-if="device.channels.length > 1 && route.section !== 'live'"
      class="device-lens-selector"
      role="group"
      aria-label="设备镜头"
    >
      <span class="device-lens-label">切换镜头</span>
      <button
        v-for="c in device.channels"
        :key="c.id"
        :class="{ selected: channel === c.id }"
        :aria-pressed="channel === c.id"
        @click="$emit('channel', c.id)"
      >
        <span
          :class="[
            'lens-status-dot',
            channelState(c.id) === 'recording'
              ? 'green'
              : ['unavailable', 'storage_unavailable', 'stalled', 'auth_required'].includes(
                    channelState(c.id),
                  )
                ? 'amber'
                : 'neutral',
          ]"
        ></span>
        <strong>镜头 {{ c.lens }}</strong>
        <span class="muted">{{ c.name }}</span>
      </button>
    </div>
  </section>
</template>
