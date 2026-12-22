<script setup lang="ts">
import { onBeforeUnmount, onMounted, useId, useTemplateRef } from "vue";
import { useTask } from "../lib/task";
import AlertBox from "./AlertBox.vue";

// A dialog with a form. It is open as long as it exists, so the parent needs a
// v-if. If the action fails, the dialog stays open and says why.
const props = defineProps<{
  title: string;
  button: string;
  danger?: boolean;
  action: () => Promise<unknown>;
}>();
const emit = defineEmits<{ close: [] }>();

const titleId = useId();
const dialog = useTemplateRef<HTMLDialogElement>("dialog");
onMounted(() => dialog.value?.showModal());
// This gives the focus back to where it was before.
onBeforeUnmount(() => dialog.value?.close());

const { busy, error, run } = useTask(async () => {
  await props.action();
  emit("close");
});

// Escape closes the dialog, too. If the action still runs, open it again: it goes
// on anyway, and its error would get lost. The cancel event is not enough for that,
// as browsers ignore what a page says when someone presses Escape twice.
function closed(): void {
  if (busy.value) dialog.value?.showModal();
  else emit("close");
}
</script>

<template>
  <dialog
    ref="dialog"
    :aria-labelledby="titleId"
    class="m-auto w-[min(32rem,calc(100%-2rem))] rounded-lg border border-line bg-panel p-5 text-ink backdrop:bg-shade"
    @close="closed"
  >
    <form class="space-y-4" @submit.prevent="run()">
      <h2 :id="titleId">{{ title }}</h2>
      <slot />
      <AlertBox v-if="error">{{ error }}</AlertBox>
      <div class="flex justify-end gap-2">
        <button
          type="button"
          class="button"
          :aria-disabled="busy"
          @click="busy || dialog?.close()"
        >
          Cancel
        </button>
        <button
          class="button"
          :class="danger ? 'button-danger' : 'button-primary'"
          :aria-disabled="busy"
        >
          {{ busy ? `${button}…` : button }}
        </button>
      </div>
    </form>
  </dialog>
</template>
