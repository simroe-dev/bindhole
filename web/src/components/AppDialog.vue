<script setup lang="ts">
import { onBeforeUnmount, onMounted, useId, useTemplateRef } from "vue";
import { useTask } from "../lib/task";
import AlertBox from "./AlertBox.vue";

// Open as long as it exists, so the parent needs a v-if. A failed action keeps
// it open, to say why.
const props = defineProps<{
  title: string;
  button: string;
  danger?: boolean;
  cancel?: string; // the other button, "Cancel" if not given
  keep?: boolean; // stays open after the action, to show its result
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
  if (!props.keep) emit("close");
});

// Escape closes it even while the action runs, and its error would get lost, so
// open it again. Preventing the cancel event is not enough: browsers ignore that
// when Escape is pressed twice.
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
          {{ cancel ?? "Cancel" }}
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
