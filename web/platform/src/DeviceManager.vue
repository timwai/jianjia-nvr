<script setup lang="ts">
import { computed, ref } from "vue";
import { request } from "./api";
import ConfirmAction from "./ConfirmAction.vue";
import DevicePrivacy from "./DevicePrivacy.vue";
type Item = Record<string, any>;
const props = defineProps<{ channels: Item[] }>();
const emit = defineEmits<{ changed: [] }>();
const editing = ref(""),
  name = ref(""),
  busy = ref(false),
  error = ref(""),
  notice = ref("");
const devices = computed(() => {
  const out: Item[] = [];
  for (const c of props.channels) {
    let d = out.find((d) => d.id === c.device_id);
    if (!d) {
      d = {
        id: c.device_id,
        name: c.name.replace(/ · 镜头 [12]$/, ""),
        model: c.model,
        channels: [],
      };
      out.push(d);
    }
    d.channels.push(c);
  }
  return out;
});
async function update(id: string, remove = false) {
  busy.value = true;
  error.value = "";
  notice.value = "";
  try {
    await request(
      "devices/" + id,
      remove ? "DELETE" : "PUT",
      remove ? undefined : { name: name.value },
    );
    editing.value = "";
    notice.value = remove ? "已移除本机接入，原有录像保留" : "设备名称已更新";
    emit("changed");
  } catch (e) {
    error.value = (e as Error).message;
  } finally {
    busy.value = false;
  }
}
</script>
<template>
  <div class="section-heading">
    <div>
      <h2>
        已接入设备 <span class="badge neutral">{{ devices.length }}</span>
      </h2>
      <p class="muted">
        管理本机名称与接入；移除设备会暂停其录像，米家绑定及已有录像保留。
      </p>
    </div>
  </div>
  <div v-if="error" class="message error" role="alert">{{ error }}</div>
  <div v-if="notice" class="message success" role="status">{{ notice }}</div>
  <section class="panel">
    <div v-if="!devices.length" class="empty">
      还没有接入设备，可先从小米账号读取并导入。
    </div>
    <div v-for="d in devices" :key="d.id" class="device-management-row">
      <div class="management-row">
        <div class="management-detail">
          <strong>{{ d.name }}</strong
          ><small
            >{{ d.model }} · {{ d.channels.length }} 个镜头 ·
            自动匹配连接</small
          >
        </div>
        <div class="row-actions">
          <button
            :disabled="busy"
            @click="
              editing = d.id;
              name = d.name;
            "
          >
            重命名</button
          ><ConfirmAction
            label="移除接入"
            :title="'移除设备「' + d.name + '」？'"
            message="将停止此设备全部镜头的持续录像并移除本机接入，保留录像文件。之后可从小米账号重新导入。"
            :disabled="busy"
            @confirm="update(d.id, true)"
          />
        </div>
      </div>
      <form
        v-if="editing === d.id"
        class="inline-edit"
        @submit.prevent="update(d.id)"
      >
        <label>设备名称<input v-model="name" maxlength="80" required /></label
        ><button type="button" @click="editing = ''">取消</button
        ><button class="primary" :disabled="busy">保存名称</button>
      </form>
      <DevicePrivacy
        v-if="d.model === 'chuangmi.camera.81ac1'"
        :channel="d.channels[0].id"
      />
    </div>
  </section>
</template>
