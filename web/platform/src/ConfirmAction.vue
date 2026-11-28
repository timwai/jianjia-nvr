<script setup lang="ts">
import { nextTick, onBeforeUnmount, ref } from "vue";
const props = withDefaults(
  defineProps<{
    label: string;
    title: string;
    message: string;
    disabled?: boolean;
    danger?: boolean;
    buttonClass?: string;
  }>(),
  { danger: true },
);
const emit = defineEmits<{ confirm: [] }>();
const open = ref(false),
  dialog = ref<HTMLElement>();
let focus: HTMLElement | null = null,
  overflow = "";
async function show() {
  focus = document.activeElement as HTMLElement;
  overflow = document.body.style.overflow;
  document.body.style.overflow = "hidden";
  open.value = true;
  await nextTick();
  dialog.value?.querySelector<HTMLElement>("button")?.focus();
}
function close() {
  if (!open.value) return;
  open.value = false;
  document.body.style.overflow = overflow;
  focus?.focus();
}
function keys(event: KeyboardEvent) {
  if (event.key === "Escape") {
    event.preventDefault();
    close();
  }
  if (event.key === "Tab") {
    const items = Array.from(
      dialog.value!.querySelectorAll<HTMLElement>("button:not(:disabled)"),
    );
    const first = items[0],
      last = items[items.length - 1];
    if (event.shiftKey && document.activeElement === first) {
      event.preventDefault();
      last?.focus();
    } else if (!event.shiftKey && document.activeElement === last) {
      event.preventDefault();
      first?.focus();
    }
  }
}
onBeforeUnmount(close);
</script>
<template>
  <button :class="[buttonClass, { danger }]" :disabled="disabled" @click="show">
    {{ label }}
  </button>
  <Teleport to="body"
    ><div v-if="open" class="overlay" @click.self="close" @keydown="keys">
      <section
        ref="dialog"
        class="dialog confirmation-dialog"
        role="alertdialog"
        aria-modal="true"
        :aria-label="title"
      >
        <h2>{{ title }}</h2>
        <p class="muted">{{ message }}</p>
        <div class="dialog-actions">
          <button @click="close">取消</button
          ><button
            :class="danger ? 'danger' : 'primary'"
            :disabled="disabled"
            @click="
              close();
              emit('confirm');
            "
          >
            确认{{ label }}
          </button>
        </div>
      </section>
    </div></Teleport
  >
</template>
