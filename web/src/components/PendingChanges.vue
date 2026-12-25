<script setup lang="ts">
import { computed } from "vue";
import { useTask } from "../lib/task";
import { useAuthStore } from "../stores/auth";
import { useBindStore } from "../stores/bind";
import { useNoticesStore } from "../stores/notices";
import AlertBox from "./AlertBox.vue";

// BIND only reads its files when someone tells it to.
const auth = useAuthStore();
const bind = useBindStore();
const notices = useNoticesStore();
// Changes of other servers of a cluster that wait for this one.
const waiting = computed(() =>
  (bind.info?.waiting ?? []).map((name) =>
    name.startsWith("option ") ? `the ${name}` : name,
  ),
);
// A reload, as only that has named read the zones that they wait for.
const command = computed(() =>
  waiting.value.length > 0 ? "reload" : bind.pending,
);
const { busy, error, run } = useTask(async () => {
  if (!command.value) return;
  const arriving = waiting.value.length > 0;
  await bind.run(command.value);
  if (arriving) {
    await bind.awaitArrival();
    bind.arrived++;
  }
  // What still waits stays in the banner.
  if (waiting.value.length === 0) notices.add("BIND uses all changes now.");
});
</script>

<template>
  <AlertBox
    v-if="command"
    kind="warn"
    class="mb-6 flex flex-wrap items-center gap-x-4 gap-y-2"
  >
    <p v-if="waiting.length > 0" class="flex-1 basis-64">
      Changes of other servers wait until this one applies its own:
      {{ waiting.join(", ") }}.
    </p>
    <p v-else class="flex-1 basis-64">
      There are saved changes that BIND does not use yet.
    </p>
    <button
      v-if="!auth.isViewer"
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
