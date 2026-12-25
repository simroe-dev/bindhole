<script setup lang="ts">
import { computed } from "vue";

// The buttons below a table that is too long for one page.
const props = defineProps<{
  total: number; // rows of all pages
  size: number; // rows of a full page
  shown: number; // rows of this page
}>();
const page = defineModel<number>("page", { required: true }); // from 0
const first = computed(() => page.value * props.size);
</script>

<template>
  <div
    v-if="total > size"
    class="flex items-center justify-end gap-2 border-t border-line p-3 text-sm"
  >
    <span class="text-muted">
      {{ first + 1 }} to {{ first + shown }} of
      {{ total }}
    </span>
    <button
      type="button"
      class="button scroll-mb-32"
      :disabled="page === 0"
      @click="page--"
    >
      Previous
    </button>
    <button
      type="button"
      class="button scroll-mb-32"
      :disabled="first + size >= total"
      @click="page++"
    >
      Next
    </button>
  </div>
</template>
