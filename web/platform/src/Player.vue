<script setup lang="ts">
import { onMounted, onBeforeUnmount, ref } from "vue";
import { request } from "./api";
const props = defineProps<{ channel: string }>();
const host = ref<HTMLElement>();
const error = ref("");
let player: any;
let generation = 0,
  index = 0;
let routes: string[] = [];
let disposed = false;
let fallbackTimer: ReturnType<typeof setTimeout> | undefined;
let connectTimer: ReturnType<typeof setTimeout> | undefined;
function failure(current: number) {
  if (disposed || current !== generation || fallbackTimer) return;
  clearTimeout(connectTimer);
  index++;
  if (index < routes.length) {
    error.value = "正在自动尝试备用连接…";
    fallbackTimer = setTimeout(() => {
      fallbackTimer = undefined;
      connect();
    }, 100);
  } else {
    error.value = "暂时无法接收画面，系统将自动重试。";
    fallbackTimer = setTimeout(() => {
      fallbackTimer = undefined;
      start();
    }, 10000);
  }
}
async function start() {
  try {
    const state = await request("channels/" + props.channel + "/connection");
    if (disposed) return;
    routes = state.streams;
    index = 0;
    if (!routes.length) throw new Error("没有可用连接");
    await connect();
  } catch {
    if (!disposed) {
      error.value = "无法匹配可用连接，系统将自动重试。";
      fallbackTimer = setTimeout(() => {
        fallbackTimer = undefined;
        start();
      }, 10000);
    }
  }
}
async function connect() {
  const current = ++generation;
  if (!host.value) return;
  error.value = "";
  try {
    const moduleURL = new URL("../video-rtc.js", location.href).href;
    const { VideoRTC } = await import(/* @vite-ignore */ moduleURL);
    if (current !== generation || !host.value) return;
    if (!customElements.get("jianjia-video"))
      customElements.define(
        "jianjia-video",
        class extends VideoRTC {
          oninit() {
            super.oninit();
            this.video.muted = true;
            this.video.addEventListener("error", () => {
              this.dispatchEvent(new CustomEvent("playback-error"));
            });
          }
          onopen() {
            const result = super.onopen();
            this.onmessage["platform"] = (msg: any) => {
              if (msg.type === "error")
                this.dispatchEvent(new CustomEvent("playback-error"));
            };
            return result;
          }
        } as unknown as CustomElementConstructor,
      );
    if (player) {
      player.ondisconnect();
      player.remove();
    }
    player = document.createElement("jianjia-video");
    player.addEventListener("playback-error", () => failure(current));
    player.mode = "mse,webrtc";
    player.pcConfig = { iceServers: [], bundlePolicy: "max-bundle" };
    player.DISCONNECT_TIMEOUT = 0;
    host.value.replaceChildren(player);
    player.video.addEventListener("loadeddata", () => {
      if (current !== generation) return;
      clearTimeout(connectTimer);
      error.value = "";
    });
    clearTimeout(connectTimer);
    connectTimer = setTimeout(() => failure(current), 20000);
    player.src = new URL(
      "../api/ws?src=" + encodeURIComponent(routes[index]),
      location.href,
    ).href;
  } catch {
    error.value = "播放器加载失败，请刷新后重试";
  }
}
onMounted(start);
onBeforeUnmount(() => {
  disposed = true;
  generation++;
  clearTimeout(fallbackTimer);
  clearTimeout(connectTimer);
  player?.ondisconnect();
  player?.remove();
});
</script>
<template>
  <div class="player-host" ref="host"></div>
  <div v-if="error" class="player-error">{{ error }}</div>
</template>
