<script setup lang="ts">
import { computed } from "vue";
import Icon from "./Icon.vue";
import {
  deviceHash,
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
  const items: [DeviceSection, string, string][] = [
    ["live", "实时画面", "live"],
  ];
  if (props.role === "admin" || props.role === "member")
    items.push(["recordings", "录像回放", "recordings"]);
  if (props.role === "admin")
    items.push(
      ["controls", "设备控制", "settings"],
      ["settings", "录像设置", "shieldCheck"],
    );
  return items;
});
const recording = computed(
  () =>
    props.device.channels.filter((c) =>
      props.health.some((h) => h.id === c.id && h.state === "recording"),
    ).length,
);
</script>
<template>
  <section class="device-heading panel" aria-label="设备详情">
    <button class="text-button" @click="$emit('back')">← 返回设备列表</button>
    <div class="device-heading-main">
      <span class="device-heading-icon"><Icon name="live" /></span>
      <div>
        <h1>{{ device.name }}</h1>
        <p class="muted">
          {{ device.model }} · {{ device.channels.length }} 个镜头 ·
          {{ recording }} 路录像正常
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
        ><Icon :name="s[2]" />{{ s[1] }}</a
      >
    </nav>
    <div
      v-if="device.channels.length > 1 && route.section !== 'live'"
      class="device-lens-selector"
      role="group"
      aria-label="设备镜头"
    >
      <button
        v-for="c in device.channels"
        :key="c.id"
        :class="{ selected: channel === c.id }"
        :aria-pressed="channel === c.id"
        @click="$emit('channel', c.id)"
      >
        镜头 {{ c.lens }}<span class="muted">{{ c.name }}</span>
      </button>
    </div>
  </section>
</template>
