<script setup lang="ts">
import { onBeforeUnmount, onMounted, reactive, ref } from "vue";
import App from "./App.vue";
import Icon from "./Icon.vue";
import ThemeButton from "./ThemeButton.vue";
import { request, type LocalUser } from "./api";
const serverHost = location.host;
const user = ref<LocalUser | null>(null),
  ready = ref(false),
  statusUnavailable = ref(false),
  initialized = ref(true),
  canSetup = ref(false);
const error = ref(""),
  busy = ref(false),
  showPassword = ref(false);
const form = reactive({
  username: "",
  password: "",
  display: "",
  remember: false,
});
const remembered = ref<{ username: string; display: string }[]>([]);
try {
  remembered.value = JSON.parse(
    localStorage.getItem("jianjia-recent-users") || "[]",
  )
    .filter(
      (u: any) =>
        typeof u.username === "string" && typeof u.display === "string",
    )
    .slice(0, 4);
} catch {}
async function status() {
  ready.value = false;
  error.value = "";
  try {
    const state = await request("auth/status");
    user.value = state.user;
    initialized.value = state.initialized;
    canSetup.value = state.can_setup;
    statusUnavailable.value = false;
  } catch (e) {
    statusUnavailable.value = true;
    error.value = (e as Error).message;
  } finally {
    ready.value = true;
  }
}
async function login() {
  if (busy.value) return;
  busy.value = true;
  error.value = "";
  try {
    const payload = initialized.value
      ? {
          username: form.username,
          password: form.password,
          remember: form.remember,
        }
      : {
          username: form.username,
          password: form.password,
          display: form.display,
          role: "admin",
          enabled: true,
          channels: [],
        };
    const account = await request(
      initialized.value ? "auth/login" : "auth/setup",
      "POST",
      payload,
    );
    if (form.remember) {
      remembered.value = [
        { username: account.username, display: account.display },
        ...remembered.value.filter((u) => u.username !== account.username),
      ].slice(0, 4);
      try {
        localStorage.setItem(
          "jianjia-recent-users",
          JSON.stringify(remembered.value),
        );
      } catch {}
    }
    form.password = "";
    initialized.value = true;
    user.value = account;
  } catch (e) {
    error.value = (e as Error).message;
    form.password = "";
  } finally {
    busy.value = false;
  }
}
async function logout() {
  try {
    await request("auth/logout", "POST", {});
    user.value = null;
    error.value = "";
    form.password = "";
  } catch (e) {
    error.value = (e as Error).message;
  }
}
function expired() {
  user.value = null;
  form.password = "";
  error.value = "登录已失效，请重新登录。";
}
onMounted(() => {
  window.addEventListener("jianjia-session-expired", expired);
  status();
});
onBeforeUnmount(() =>
  window.removeEventListener("jianjia-session-expired", expired),
);
</script>
<template>
  <div v-if="!ready" class="auth-shell">
    <div class="auth-card">
      <span class="brand-symbol">见</span>
      <h1>正在连接见家 NVR</h1>
      <p>读取本机登录状态…</p>
    </div>
  </div>
  <App v-else-if="user" :user="user" @logout="logout" />
  <div v-else-if="statusUnavailable" class="auth-shell">
    <div class="auth-theme"><ThemeButton /></div>
    <section class="auth-card">
      <span class="brand-symbol">见</span>
      <h1>暂时无法连接见家 NVR</h1>
      <p>
        请检查网络与本地服务，然后重试。实时画面、录像和账号信息需要连接服务后读取。
      </p>
      <button class="primary" @click="status()">重新连接</button>
    </section>
  </div>
  <div v-else class="auth-shell">
    <div class="auth-theme"><ThemeButton /></div>
    <section class="auth-card">
      <div class="auth-brand">
        <span class="brand-symbol">见</span>
        <div>
          <h1>见家 NVR</h1>
          <p>{{ serverHost }}</p>
        </div>
      </div>
      <div class="auth-intro">
        <h2>{{ initialized ? "欢迎回家" : "创建本机管理员" }}</h2>
        <p>
          {{
            initialized
              ? "登录后查看你的摄像头与录像。"
              : "设置管理账号，保护摄像头与录像访问。"
          }}
        </p>
      </div>
      <div
        v-if="remembered.length && initialized"
        class="recent-users"
        aria-label="最近登录账号"
      >
        <button
          v-for="u in remembered"
          :class="{ selected: form.username === u.username }"
          @click="
            form.username = u.username;
            form.password = '';
          "
        >
          <span class="avatar">{{ u.display.slice(0, 1) }}</span
          ><span
            >{{ u.display }}<small>@{{ u.username }}</small></span
          >
        </button>
      </div>
      <div v-if="error" class="message error" role="alert">{{ error }}</div>
      <div v-if="!initialized && !canSetup" class="message error">
        请在服务所在电脑打开管理页面，创建首位管理员。
      </div>
      <form @submit.prevent="login" class="auth-form">
        <label
          >账号<input
            v-model.trim="form.username"
            autocomplete="username"
            pattern="[A-Za-z0-9][A-Za-z0-9_.-]{2,31}"
            placeholder="输入用户名"
            required
            maxlength="32"
        /></label>
        <label v-if="!initialized"
          >显示名称<input
            v-model.trim="form.display"
            autocomplete="nickname"
            placeholder="例如：家庭管理员"
            required
            maxlength="100"
        /></label>
        <label
          >密码
          <div class="password-field">
            <input
              v-model="form.password"
              :type="showPassword ? 'text' : 'password'"
              :autocomplete="initialized ? 'current-password' : 'new-password'"
              :minlength="initialized ? undefined : 8"
              maxlength="72"
              required
              :placeholder="initialized ? '输入密码' : '至少 8 位密码'"
            /><button
              type="button"
              @click="showPassword = !showPassword"
              :aria-label="showPassword ? '隐藏密码' : '显示密码'"
            >
              <Icon :name="showPassword ? 'eyeOff' : 'eye'" />
            </button></div
        ></label>
        <label v-if="initialized" class="check-label"
          ><input
            type="checkbox"
            v-model="form.remember"
          />保持登录并记住此账号</label
        >
        <button class="primary" :disabled="busy || (!initialized && !canSetup)">
          {{ busy ? "正在验证…" : initialized ? "登录" : "创建管理员并登录" }}
        </button>
      </form>
      <p class="auth-foot">
        {{
          initialized
            ? "账号由本机管理员管理。"
            : "此账号独立于小米账号，不设默认密码。"
        }}
      </p>
    </section>
  </div>
</template>
