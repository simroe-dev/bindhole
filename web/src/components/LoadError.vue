<script setup lang="ts">
import AlertBox from "./AlertBox.vue";

// Says why a page, or a part of it, could not be loaded.
defineProps<{ error: string }>();
defineEmits<{ retry: [] }>();
</script>

<template>
  <AlertBox v-if="error" class="flex flex-wrap items-center gap-3">
    <span class="flex-1">{{ error }}</span>
    <button type="button" class="button text-ink" @click="$emit('retry')">
      Try again
    </button>
  </AlertBox>
</template>
