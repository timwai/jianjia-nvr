<script setup lang="ts">
import Icon from "./Icon.vue";
import { themeState, toggleTheme } from "./pwa";
</script>
<template>
  <button
    class="theme-button"
    @click="toggleTheme()"
    :aria-label="themeState === 'light' ? '切换深色主题' : '切换浅色主题'"
  >
    <Icon :name="themeState === 'light' ? 'moon' : 'sun'" /><span>{{
      themeState === "light" ? "深色静夜" : "浅色暖玉"
    }}</span>
  </button>
</template>
