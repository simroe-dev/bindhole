<script setup lang="ts">
import { ref, watch } from "vue";
import type { RateLimit } from "../api/types";
import FormField from "./FormField.vue";

// rate-limit: null without a number.
defineProps<{ label: string; hint: string }>();
const model = defineModel<RateLimit | null>({ required: true });

const rate = ref<number | "">(model.value?.responses_per_second ?? "");
const logOnly = ref(model.value?.log_only ?? false);
watch([rate, logOnly], () => {
  model.value =
    rate.value === ""
      ? null
      : { responses_per_second: rate.value, log_only: logOnly.value };
});
</script>

<template>
  <div role="group" :aria-label="label" class="space-y-2">
    <FormField v-slot="field" :label="label" :hint="hint">
      <input
        v-bind="field"
        v-model="rate"
        type="number"
        min="1"
        max="1000"
        class="input"
        placeholder="no limit"
      />
    </FormField>
    <label v-if="rate !== ''" class="flex items-center gap-2 text-sm">
      <input v-model="logOnly" type="checkbox" />
      Only log what it would drop, and drop nothing
    </label>
  </div>
</template>
