<script setup lang="ts">
import { ref, watch } from "vue";
import FormField from "./FormField.vue";

// What named says if someone asks for its version: the truth (null), nothing
// ("none") or a text. The kind is not derived from the text, as that could begin
// with the word none.
defineProps<{ label: string; hint: string }>();
const model = defineModel<string | null>({ required: true });

const kind = ref(
  model.value === null ? "real" : model.value === "none" ? "none" : "text",
);
const text = ref(kind.value === "text" ? model.value! : "");
watch([kind, text], () => {
  model.value =
    kind.value === "real" ? null : kind.value === "none" ? "none" : text.value;
});
</script>

<template>
  <div class="grid gap-4 sm:grid-cols-2">
    <FormField v-slot="field" :label="label" :hint="hint">
      <select v-bind="field" v-model="kind" class="input">
        <option value="real">Not set: the real version</option>
        <option value="none">No answer</option>
        <option value="text">A text of your own</option>
      </select>
    </FormField>
    <FormField v-if="kind === 'text'" v-slot="field" label="Text">
      <input v-bind="field" v-model="text" class="input" maxlength="255" />
    </FormField>
  </div>
</template>
