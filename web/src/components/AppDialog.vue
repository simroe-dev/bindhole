<script setup lang="ts">
import {
  computed,
  onBeforeUnmount,
  onMounted,
  ref,
  useId,
  useTemplateRef,
} from "vue";

import { confirmedZoneApi, zoneApi, type ZoneApi } from "../api";
import { ApiError } from "../api/client";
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
  // Changes zones through what it gets, which confirms after a guardrail.
  action: (zones: ZoneApi) => Promise<unknown>;
}>();
const emit = defineEmits<{ close: [] }>();

const titleId = useId();
const dialog = useTemplateRef<HTMLDialogElement>("dialog");
onMounted(() => dialog.value?.showModal());
// This gives the focus back to where it was before.
onBeforeUnmount(() => dialog.value?.close());

// A guardrail refused the change, and nothing has been edited since.
const refused = ref(false);
const label = computed(() => (refused.value ? "Do it anyway" : props.button));

const { busy, error, run } = useTask(async () => {
  try {
    await props.action(refused.value ? confirmedZoneApi : zoneApi);
  } catch (e) {
    refused.value = e instanceof ApiError && e.key === "guardrail";
    throw e;
  }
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
    <form class="space-y-4" @input="refused = false" @submit.prevent="run()">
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
          :class="danger || refused ? 'button-danger' : 'button-primary'"
          :aria-disabled="busy"
        >
          {{ busy ? `${label}…` : label }}
        </button>
      </div>
    </form>
  </dialog>
</template>
