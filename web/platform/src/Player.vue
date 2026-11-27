<script setup lang="ts">
import { onMounted, onBeforeUnmount, ref, watch } from "vue";
const props = defineProps<{ stream: string }>();
const host = ref<HTMLElement>();
const error = ref("");
let player: any;
let generation = 0;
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
    player.addEventListener("playback-error", () => {
      error.value = "画面连接或解码失败，请检查告警中心并尝试其他连接。";
    });
    player.mode = "mse,webrtc";
    player.pcConfig = { iceServers: [], bundlePolicy: "max-bundle" };
    player.DISCONNECT_TIMEOUT = 0;
    host.value.replaceChildren(player);
    player.video.addEventListener("loadeddata", () => {
      error.value = "";
    });
    player.src = new URL(
      "../api/ws?src=" + encodeURIComponent(props.stream),
      location.href,
    ).href;
  } catch {
    error.value = "播放器加载失败，请刷新后重试";
  }
}
onMounted(connect);
watch(() => props.stream, connect);
onBeforeUnmount(() => {
  generation++;
  player?.ondisconnect();
  player?.remove();
});
</script>
<template>
  <div class="player-host" ref="host"></div>
  <div v-if="error" class="player-error">{{ error }}</div>
</template>
