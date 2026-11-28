<script setup lang="ts">
import { onMounted, ref } from "vue";
import { request } from "./api";
import ConfirmAction from "./ConfirmAction.vue";
const props = defineProps<{ channel: string }>();
const shielded = ref<boolean>(),
  supported = ref(true),
  busy = ref(false),
  error = ref("");
async function refresh() {
  busy.value = true;
  error.value = "";
  try {
    const v = await request("channels/" + props.channel + "/privacy");
    supported.value = v.supported;
    shielded.value = v.shielded;
  } catch (e) {
    error.value = (e as Error).message;
  } finally {
    busy.value = false;
  }
}
async function toggle() {
  busy.value = true;
  error.value = "";
  try {
    const v = await request("channels/" + props.channel + "/privacy", "PUT", {
      shielded: !shielded.value,
    });
    shielded.value = v.shielded;
    if (!v.confirmed) error.value = "设备尚未确认目标状态，请稍后刷新核对";
  } catch (e) {
    error.value = (e as Error).message;
  } finally {
    busy.value = false;
  }
}
onMounted(refresh);
</script>
<template>
  <div v-if="supported" class="device-privacy">
    <div class="row-actions">
      <span
        :class="[
          'badge',
          shielded === undefined ? 'neutral' : shielded ? 'amber' : 'green',
        ]"
        >{{
          shielded === undefined
            ? "遮蔽状态未知"
            : shielded
              ? "已物理遮蔽"
              : "镜头已开启"
        }}</span
      ><button :disabled="busy" @click="refresh">读取状态</button
      ><ConfirmAction
        v-if="shielded !== undefined"
        :label="shielded ? '开启镜头' : '物理遮蔽'"
        :title="shielded ? '解除物理遮蔽？' : '开启物理遮蔽？'"
        :message="
          shielded
            ? '镜头将恢复开启，画面和已启用的录像将恢复。'
            : '镜头将进入物理遮蔽，实时画面和录像会中断。录像策略保留，解除遮蔽后自动恢复。'
        "
        :danger="false"
        :disabled="busy"
        @confirm="toggle"
      />
    </div>
    <small v-if="error" class="error-text" role="alert">{{ error }}</small>
  </div>
</template>
