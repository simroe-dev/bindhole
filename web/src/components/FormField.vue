<script setup lang="ts">
import { useId } from "vue";

// A label and a hint for an input. The input is in the slot, and gets what
// connects it with both as slot props: <input v-bind="field" />
defineProps<{ label: string; hint?: string | undefined }>();
const id = useId();
</script>

<template>
  <div>
    <label :for="id" class="label">{{ label }}</label>
    <slot v-bind="{ id, 'aria-describedby': hint && `${id}-hint` }" />
    <p v-if="hint" :id="`${id}-hint`" class="hint mt-1 wrap-anywhere">
      {{ hint }}
    </p>
  </div>
</template>
