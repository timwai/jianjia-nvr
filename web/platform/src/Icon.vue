<script setup lang="ts">
import { icons } from "./icons";
defineProps<{ name: string }>();
</script>
<template>
  <span
    class="svg-icon"
    aria-hidden="true"
    v-html="icons[name] || icons.live"
  ></span>
</template>
