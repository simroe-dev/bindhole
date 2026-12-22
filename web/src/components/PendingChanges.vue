<script setup lang="ts">
import { useTask } from "../lib/task";
import { useBindStore } from "../stores/bind";
import { useNoticesStore } from "../stores/notices";
import AlertBox from "./AlertBox.vue";

// BIND only reads its files when someone tells it to.
const bind = useBindStore();
const notices = useNoticesStore();
const { busy, error, run } = useTask(async () => {
  if (!bind.pending) return;
  await bind.run(bind.pending);
  notices.add("BIND uses your changes now.");
});
</script>

<template>
  <AlertBox
    v-if="bind.pending"
    kind="warn"
    class="mb-6 flex flex-wrap items-center gap-x-4 gap-y-2"
  >
    <p class="flex-1 basis-64">
      Your changes are saved, but BIND does not use them yet.
    </p>
    <button
      type="button"
      class="button button-primary"
      :aria-disabled="busy"
      @click="run()"
    >
      {{ busy ? "Applying…" : "Apply changes" }}
    </button>
    <p v-if="error" role="alert" class="basis-full text-bad">{{ error }}</p>
  </AlertBox>
</template>
