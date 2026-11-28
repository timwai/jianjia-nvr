<script setup lang="ts">
import {
  onMounted,
  onBeforeUnmount,
  nextTick,
  reactive,
  ref,
  watch,
} from "vue";
import { request, type LocalUser } from "./api";
import Icon from "./Icon.vue";
import DeviceManager from "./DeviceManager.vue";
const props = defineProps<{
  user: LocalUser;
  channels: Record<string, any>[];
}>();
const emit = defineEmits<{ changed: [] }>();
const users = ref<LocalUser[]>([]),
  accounts = ref<Record<string, any>[]>([]),
  error = ref(""),
  notice = ref(""),
  busy = ref(false),
  loading = ref(true);
const modal = ref(""),
  allChannels = ref(true),
  devices = ref<Record<string, any>[]>([]),
  selectedDevices = ref<string[]>([]),
  deviceAccount = ref("");
const form = reactive<Record<string, any>>({}),
  auth = reactive({
    account_id: "",
    username: "",
    password: "",
    region: "cn",
    flow: "",
    step: "password",
    captcha: "",
    verify: "",
  }),
  challenge = ref<Record<string, any>>({});
const roleNames: Record<string, string> = {
  admin: "管理员",
  member: "成员",
  viewer: "只读",
};
let authorization: AbortController | undefined;
const dialog = ref<HTMLElement>();
let previousFocus: HTMLElement | null = null,
  previousOverflow = "";
watch(modal, async (value) => {
  if (value) {
    previousFocus = document.activeElement as HTMLElement;
    previousOverflow = document.body.style.overflow;
    document.body.style.overflow = "hidden";
    await nextTick();
    dialog.value?.querySelector<HTMLElement>("button,input,select")?.focus();
  } else {
    document.body.style.overflow = previousOverflow;
    previousFocus?.focus();
  }
});
function trapFocus(event: KeyboardEvent) {
  if (event.key !== "Tab" || !dialog.value) return;
  const nodes = Array.from(
    dialog.value.querySelectorAll<HTMLElement>(
      "button:not(:disabled),input:not(:disabled),select:not(:disabled),a[href]",
    ),
  ).filter((el) => el.getClientRects().length);
  if (!nodes.length) return;
  const first = nodes[0],
    last = nodes[nodes.length - 1];
  if (event.shiftKey && document.activeElement === first) {
    event.preventDefault();
    last.focus();
  } else if (!event.shiftKey && document.activeElement === last) {
    event.preventDefault();
    first.focus();
  }
}
const regionNames: Record<string, string> = {
  cn: "中国大陆",
  sg: "新加坡",
  de: "欧洲",
  us: "美国",
  ru: "俄罗斯",
  i2: "印度",
};
const fmt = (v: string) =>
  !v || v.startsWith("0001")
    ? "尚无记录"
    : new Date(v).toLocaleString("zh-CN", { hour12: false });
async function load() {
  const result = await Promise.all([
    request("users"),
    request("xiaomi/accounts"),
  ]);
  users.value = result[0];
  accounts.value = result[1];
}
async function act(fn: () => Promise<void>) {
  if (busy.value) return;
  busy.value = true;
  error.value = "";
  notice.value = "";
  try {
    await fn();
    await load();
    emit("changed");
  } catch (e) {
    if ((e as Error).name !== "AbortError") error.value = (e as Error).message;
    try {
      await load();
    } catch {}
  } finally {
    busy.value = false;
    loading.value = false;
  }
}
function editUser(user?: LocalUser) {
  Object.keys(form).forEach((k) => delete form[k]);
  Object.assign(
    form,
    user
      ? { ...user, channels: [...(user.channels || [])], password: "" }
      : {
          username: "",
          display: "",
          role: "member",
          enabled: true,
          channels: [],
          password: "",
        },
  );
  allChannels.value = !form.channels.length;
  modal.value = "user";
  error.value = "";
}
async function saveUser() {
  if (!allChannels.value && form.role !== "admin" && !form.channels.length) {
    error.value = "至少选择一个通道，或选择全部通道。";
    return;
  }
  await act(async () => {
    await request(
      form.id ? "users/" + form.id : "users",
      form.id ? "PUT" : "POST",
      {
        username: form.username,
        display: form.display,
        role: form.role,
        enabled: form.enabled,
        channels:
          allChannels.value || form.role === "admin" ? [] : form.channels,
        password: form.password,
      },
    );
    form.password = "";
    modal.value = "";
    notice.value = "账号已保存，原登录会话已撤销。";
  });
}
function openAuth(account?: Record<string, any>) {
  Object.assign(auth, {
    account_id: account?.id || "",
    username: account?.account || "",
    password: "",
    region: account?.region || "cn",
    flow: "",
    step: "password",
    captcha: "",
    verify: "",
  });
  challenge.value = {};
  modal.value = "xiaomi";
  error.value = "";
}
function close() {
  authorization?.abort();
  if (auth.flow) {
    void request("xiaomi/auth/" + auth.flow, "DELETE").catch(() => {});
    auth.flow = "";
  }
  modal.value = "";
  auth.password = "";
  auth.captcha = "";
  auth.verify = "";
  form.password = "";
}
function restartAuthorization() {
  authorization?.abort();
  if (auth.flow)
    void request("xiaomi/auth/" + auth.flow, "DELETE").catch(() => {});
  auth.flow = "";
  auth.step = "password";
  auth.password = "";
  auth.captcha = "";
  auth.verify = "";
  challenge.value = {};
  error.value = "";
}
async function authorize() {
  await act(async () => {
    authorization = new AbortController();
    const payload = auth.flow
      ? { flow: auth.flow, captcha: auth.captcha, verify: auth.verify }
      : {
          username: auth.username,
          password: auth.password,
          region: auth.region,
          account_id: auth.account_id,
        };
    const result = await request(
      "xiaomi/auth",
      "POST",
      payload,
      authorization.signal,
    );
    authorization = undefined;
    auth.password = "";
    auth.captcha = "";
    auth.verify = "";
    if (result.step === "completed") {
      close();
      notice.value = "小米账号授权已保存，可读取并导入摄像头。";
    } else {
      auth.flow = result.flow;
      auth.step = result.step;
      challenge.value = result.challenge || {};
    }
  });
}
async function openDevices(account: Record<string, any>) {
  await act(async () => {
    devices.value = await request("xiaomi/accounts/" + account.id + "/devices");
    selectedDevices.value = [];
    deviceAccount.value = account.id;
    modal.value = "devices";
  });
}
async function importDevices() {
  await act(async () => {
    await request(
      "xiaomi/accounts/" + deviceAccount.value + "/import",
      "POST",
      { dids: selectedDevices.value },
    );
    close();
    notice.value =
      "摄像头已导入，录像默认暂停，连接将自动匹配，可在设置中选择录像库并开启录像。";
  });
}
onMounted(() => act(async () => {}));
onBeforeUnmount(() => {
  close();
  document.body.style.overflow = previousOverflow;
});
</script>
<template>
  <div v-if="error" class="message error" role="alert">
    {{ error }}<button @click="error = ''">关闭</button>
  </div>
  <div v-if="notice" class="message success" role="status">{{ notice }}</div>
  <div class="section-heading">
    <h2>
      小米接入账号 <span class="badge neutral">{{ accounts.length }}</span>
    </h2>
    <button class="primary" @click="openAuth()">
      <Icon name="plus" />添加小米账号
    </button>
  </div>
  <div v-if="loading" class="empty panel">正在读取账号…</div>
  <div v-else-if="!accounts.length" class="empty panel">
    还没有小米账号。添加授权后，可读取并导入你的摄像头。
  </div>
  <section class="account-grid">
    <article v-for="a in accounts" :key="a.id" class="panel account-card">
      <div class="account-head">
        <span class="account-mi">MI</span>
        <div>
          <h3>{{ a.account }}</h3>
          <small
            >UID {{ a.id }} · {{ regionNames[a.region] || a.region }}</small
          >
        </div>
        <span
          :class="[
            'badge',
            a.state === 'ready'
              ? 'green'
              : a.state === 'unavailable'
                ? 'red'
                : 'amber',
          ]"
          >{{
            a.state === "ready"
              ? "已授权"
              : a.state === "unavailable"
                ? "连接异常"
                : "待验证"
          }}</span
        >
      </div>
      <div class="account-devices">
        <span v-for="name in a.names" class="badge neutral">{{
          name
        }}</span><span v-if="!a.names?.length" class="muted">尚未导入通道</span>
      </div>
      <p class="account-meta">
        {{ a.devices }} 台设备 · {{ a.channels }} 通道
        <small>更新于 {{ fmt(a.updated) }}</small>
      </p>
      <div class="card-actions">
        <button :disabled="busy" @click="openAuth(a)">更新授权</button
        ><button :disabled="busy" @click="openDevices(a)">
          <Icon name="refresh" />读取设备</button
        ><button
          class="text-button danger"
          :disabled="busy"
          @click="
            modal = 'remove-xiaomi';
            form.target = a;
          "
        >
          解绑
        </button>
      </div>
    </article>
  </section>
  <DeviceManager :channels="channels" @changed="emit('changed')" />
  <div class="section-heading">
    <h2>
      本机管理账号 <span class="badge neutral">{{ users.length }}</span>
    </h2>
    <button @click="editUser()"><Icon name="plus" />添加本机账号</button>
  </div>
  <section class="panel user-list">
    <div v-for="u in users" :key="u.id" class="user-row">
      <span class="avatar">{{ u.display.slice(0, 1).toUpperCase() }}</span>
      <div class="user-detail">
        <h3>
          {{ u.display }} <small>@{{ u.username }}</small
          ><span :class="['badge', u.role === 'admin' ? 'green' : 'neutral']">{{
            roleNames[u.role]
          }}</span
          ><span v-if="u.id === user.id" class="badge green">当前</span
          ><span v-if="!u.enabled" class="badge neutral">已停用</span>
        </h3>
        <p class="muted">
          {{
            u.channels?.length
              ? u.channels
                  .map((id) => channels.find((c) => c.id === id)?.name || id)
                  .join("、")
              : "全部通道"
          }}
          ·
          {{
            u.role === "viewer"
              ? "仅实时观看"
              : u.role === "member"
                ? "观看、回放与导出"
                : "全部管理权限"
          }}
        </p>
        <small>最近登录 {{ fmt(u.last_login) }}</small>
      </div>
      <div class="card-actions">
        <button :disabled="busy" @click="editUser(u)">编辑</button
        ><template v-if="u.id !== user.id"
          ><button
            :disabled="busy"
            @click="
              act(async () => {
                await request('users/' + u.id, 'PUT', {
                  username: u.username,
                  display: u.display,
                  role: u.role,
                  channels: u.channels,
                  enabled: !u.enabled,
                  password: '',
                });
                notice = u.enabled
                  ? '账号已停用，登录会话已撤销。'
                  : '账号已启用。';
              })
            "
          >
            {{ u.enabled ? "停用" : "启用" }}</button
          ><button
            class="text-button danger"
            :disabled="busy"
            @click="
              modal = 'remove-user';
              form.target = u;
            "
          >
            移除
          </button></template
        >
      </div>
    </div>
  </section>
  <Teleport to="body">
    <div
      v-if="modal"
      class="modal-backdrop"
      @click.self="close()"
      @keydown.esc="close()"
    >
      <section
        ref="dialog"
        class="modal panel account-modal"
        role="dialog"
        aria-modal="true"
        aria-labelledby="account-modal-title"
        @keydown="trapFocus"
      >
        <div class="section-heading">
          <h2 id="account-modal-title">
            {{
              modal === "user"
                ? form.id
                  ? "编辑本机账号"
                  : "添加本机账号"
                : modal === "xiaomi"
                  ? "小米账号授权"
                  : modal === "devices"
                    ? "导入摄像头"
                    : "确认移除"
            }}
          </h2>
          <button
            class="icon-button"
            @click="close()"
            aria-label="关闭账号窗口"
          >
            <Icon name="close" />
          </button>
        </div>
        <div v-if="error" class="message error" role="alert">{{ error }}</div>
        <form
          v-if="modal === 'user'"
          @submit.prevent="saveUser"
          class="account-form"
        >
          <div class="form-grid">
            <label
              >用户名<input
                v-model.trim="form.username"
                pattern="[A-Za-z0-9][A-Za-z0-9_.-]{2,31}"
                maxlength="32"
                required
                autocomplete="off" /></label
            ><label
              >显示名称<input
                v-model.trim="form.display"
                maxlength="100"
                required
            /></label>
          </div>
          <label
            >角色权限<select
              v-model="form.role"
              :disabled="form.id === user.id"
            >
              <option value="admin">管理员 · 全部控制与系统设置</option>
              <option value="member">成员 · 实时观看、回放与导出</option>
              <option value="viewer">只读 · 仅实时观看</option>
            </select></label
          >
          <fieldset v-if="form.role !== 'admin'" class="channel-scope">
            <legend>通道范围</legend>
            <label class="check-label"
              ><input
                v-model="allChannels"
                type="checkbox"
              />全部通道（含以后新增通道）</label
            ><template v-if="!allChannels"
              ><label v-for="c in channels" class="check-label"
                ><input
                  type="checkbox"
                  :value="c.id"
                  v-model="form.channels"
                />{{ c.name }}</label
              ></template
            >
          </fieldset>
          <label
            >{{ form.id ? "新密码（留空保留原密码）" : "登录密码"
            }}<input
              v-model="form.password"
              type="password"
              autocomplete="new-password"
              :required="!form.id"
              minlength="8"
              maxlength="72"
          /></label>
          <p v-if="form.id === user.id" class="muted">保存后需重新登录。</p>
          <div class="modal-actions">
            <button type="button" @click="close()">取消</button
            ><button class="primary" :disabled="busy">
              {{ busy ? "保存中…" : "保存账号" }}
            </button>
          </div>
        </form>
        <form
          v-else-if="modal === 'xiaomi'"
          @submit.prevent="authorize"
          class="account-form"
        >
          <div class="auth-steps">
            <span :class="{ active: auth.step === 'password' }"
              >1. 账号密码</span
            ><span :class="{ active: auth.step === 'captcha' }"
              >2. 图形验证码</span
            ><span :class="{ active: auth.step === 'verify' }"
              >3. 二次验证</span
            >
          </div>
          <template v-if="auth.step === 'password'"
            ><label
              >小米账号 / 手机号 / 邮箱<input
                v-model.trim="auth.username"
                autocomplete="off"
                required /></label
            ><label
              >账号密码<input
                type="password"
                v-model="auth.password"
                autocomplete="off"
                required /></label
            ><label
              >服务器区域<select v-model="auth.region">
                <option v-for="(name, id) in regionNames" :value="id">
                  {{ name }} ({{ id }})
                </option>
              </select></label
            ></template
          >
          <template v-else-if="auth.step === 'captcha'"
            ><img
              :src="'data:image/png;base64,' + challenge.captcha"
              alt="小米图形验证码"
              class="captcha-image" /><label
              >输入图中字符<input
                v-model.trim="auth.captcha"
                autocomplete="off"
                required
                maxlength="64" /></label
          ></template>
          <template v-else
            ><p class="info-strip">
              验证码已发送至
              {{
                challenge.verify_phone ||
                challenge.verify_email ||
                "账号绑定的验证方式"
              }}
            </p>
            <label
              >安全验证码<input
                v-model.trim="auth.verify"
                inputmode="numeric"
                autocomplete="one-time-code"
                required
                maxlength="64" /></label
          ></template>
          <p class="muted">
            密码仅用于本次小米授权。令牌保存在本机，不进入录像恢复包。
          </p>
          <div class="modal-actions">
            <button
              v-if="auth.step !== 'password'"
              type="button"
              @click="restartAuthorization()"
            >
              重新输入账号密码
            </button>
            <button type="button" @click="close()">取消</button
            ><button class="primary" :disabled="busy">
              {{
                busy
                  ? "正在验证…"
                  : auth.step === "password"
                    ? "登录小米账号"
                    : "提交验证码"
              }}
            </button>
          </div>
        </form>
        <form
          v-else-if="modal === 'devices'"
          @submit.prevent="importDevices"
          class="account-form"
        >
          <p class="muted">
            选择要导入的摄像头。已有设备按账号与设备编号合并，双镜头分别管理。
          </p>
          <label v-for="d in devices" class="device-option"
            ><input
              type="checkbox"
              v-model="selectedDevices"
              :value="d.did"
            /><span
              ><strong>{{ d.name || d.model }}</strong
              ><small>{{ d.model }} · {{ d.did }}</small></span
            ></label
          >
          <div v-if="!devices.length" class="empty">
            当前账号区域未找到摄像头。
          </div>
          <div class="modal-actions">
            <button type="button" @click="close()">取消</button
            ><button
              class="primary"
              :disabled="busy || !selectedDevices.length"
            >
              导入所选摄像头
            </button>
          </div>
        </form>
        <div v-else>
          <p>
            确认{{ modal === "remove-user" ? "移除账号" : "解绑小米账号" }}「{{
              form.target?.display || form.target?.account
            }}」？
          </p>
          <p class="muted">
            {{
              modal === "remove-user"
                ? "该账号的登录会话将立即失效。"
                : "正在被通道使用的账号不能解绑，录像文件会保留。"
            }}
          </p>
          <div class="modal-actions">
            <button @click="close()">取消</button
            ><button
              :disabled="busy"
              class="danger"
              @click="
                act(async () => {
                  await request(
                    (modal === 'remove-user' ? 'users/' : 'xiaomi/accounts/') +
                      form.target.id,
                    'DELETE',
                  );
                  close();
                  notice = '账号已移除。';
                })
              "
            >
              确认移除
            </button>
          </div>
        </div>
      </section>
    </div>
  </Teleport>
</template>
