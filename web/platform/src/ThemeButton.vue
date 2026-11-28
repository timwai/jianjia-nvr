<script setup lang="ts">
import { ref, watch } from "vue";
import Icon from "./Icon.vue";
const theme = ref(document.documentElement.dataset.theme || "light");
watch(theme, (value) => {
  document.documentElement.dataset.theme = value;
  try {
    localStorage.setItem("jianjia-theme", value);
  } catch {}
});
</script>
<template>
  <button
    class="theme-button"
    @click="theme = theme === 'light' ? 'dark' : 'light'"
    :aria-label="theme === 'light' ? '切换深色主题' : '切换浅色主题'"
  >
    <Icon :name="theme === 'light' ? 'moon' : 'sun'" /><span>{{
      theme === "light" ? "深色静夜" : "浅色暖玉"
    }}</span>
  </button>
</template>
