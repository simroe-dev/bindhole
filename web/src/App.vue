<script setup lang="ts">
import { useNoticesStore } from "./stores/notices";
import "./lib/theme";

const notices = useNoticesStore();
</script>

<template>
  <RouterView />

  <!-- Centred, so it does not cover the buttons on the right of the tables. -->
  <div role="status" class="fixed inset-x-4 bottom-4 z-10 mx-auto w-fit">
    <p
      v-for="notice in notices.notices"
      :key="notice.id"
      class="mt-2 flex items-center justify-between gap-4 rounded-md border border-edge bg-raised px-4 py-2 text-sm shadow-lg"
    >
      {{ notice.text }}
      <button
        type="button"
        class="cursor-pointer text-muted hover:text-ink"
        aria-label="Close this message"
        @click="notices.remove(notice.id)"
      >
        ×
      </button>
    </p>
  </div>
</template>
