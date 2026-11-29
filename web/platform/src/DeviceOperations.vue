<script setup lang="ts">
import Player from "./Player.vue";
import CameraControls from "./CameraControls.vue";
import DevicePrivacy from "./DevicePrivacy.vue";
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
</script>
<template>
  <div v-if="section === 'controls'" class="device-control-grid">
    <section class="panel live-card">
      <div class="section-heading">
        <div>
          <h2>操作预览</h2>
          <p class="muted">画面默认静音，连接由系统自动选择。</p>
        </div>
      </div>
      <div class="live-screen">
        <Player :key="channel" :channel="channel" />
      </div>
      <CameraControls :key="'controls-' + channel" :channel="channel" />
      <p class="device-operation-note muted">
        支持的云台操作会显示在画面下方；固定镜头不显示方向控制。
      </p>
    </section>
    <section class="panel padded">
      <h2>镜头与隐私</h2>
      <template v-if="device.model === 'chuangmi.camera.81ac1'">
        <p class="muted">物理遮蔽会中断画面与录像，解除后按原策略恢复。</p>
        <DevicePrivacy :key="channel" :channel="channel" />
      </template>
      <p v-else class="muted">当前型号暂未提供物理遮蔽控制。</p>
      <p v-if="device.channels.length > 1" class="device-operation-note muted">
        双镜头属于同一设备。云台能力由设备提供，部分镜头共用转动机构。
      </p>
    </section>
  </div>
  <div v-else class="device-recording-settings">
    <section
      v-for="c in device.channels.filter((c) => c.id === channel)"
      :key="c.id"
      class="panel padded"
    >
      <div class="section-heading">
        <h2>{{ c.name }}</h2>
        <span :class="['badge', policy(c.id).enabled ? 'green' : 'neutral']">{{
          policy(c.id).enabled ? "持续录像已开启" : "录像已暂停"
        }}</span>
      </div>
      <p class="muted">连接自动匹配，录像按系统分片策略保存。</p>
      <div class="device-policy-actions">
        <label
          >录像库<select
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
      <div class="device-health-detail">
        <span>{{ healthFor(c.id).reason || "正在读取健康状态" }}</span
        ><span
          >抽样解码：{{
            healthFor(c.id).decode_result === "passed"
              ? "通过"
              : healthFor(c.id).decode_result || "尚未检测"
          }}</span
        >
      </div>
    </section>
  </div>
</template>
