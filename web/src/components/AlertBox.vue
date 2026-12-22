<script setup lang="ts">
// A message that stays until its reason is gone.
const { kind = "bad" } = defineProps<{ kind?: "bad" | "warn" }>();
</script>

<template>
  <div
    :role="kind === 'bad' ? 'alert' : undefined"
    class="rounded-md border px-3 py-2 text-sm wrap-anywhere"
    :class="
      kind === 'bad'
        ? 'border-bad bg-bad-soft text-bad'
        : 'border-warn bg-warn-soft text-warn'
    "
  >
    <slot />
  </div>
</template>
