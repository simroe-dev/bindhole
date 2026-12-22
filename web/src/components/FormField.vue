<script setup lang="ts">
import { useId } from "vue";

// Label and hint for the input in the slot, which connects to them with
// <input v-bind="field" />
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
