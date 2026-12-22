<script setup lang="ts">
// A number that matters, with a line below that explains it.
defineProps<{ label: string; value: string | number }>();
</script>

<template>
  <div class="panel flex flex-col gap-1">
    <p class="text-sm text-muted">{{ label }}</p>
    <p class="text-2xl font-semibold">{{ value }}</p>
    <p class="hint mt-auto wrap-anywhere"><slot /></p>
  </div>
</template>
