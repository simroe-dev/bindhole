<script setup lang="ts">
import { computed, ref, watch } from "vue";
import FormField from "./FormField.vue";

// What named answers to a question about itself: its default (null), a word
// like "none" or a text. The kind is not derived from the text, which could
// begin with such a word.
const props = defineProps<{
  label: string;
  hint: string;
  words: Record<string, string>; // written without quotes, with their labels
  unset?: string; // the label for null; without it, there is no such choice
}>();
const model = defineModel<string | null>({ required: true });

const choices = computed(() => {
  const unset = props.unset === undefined ? [] : [["unset", props.unset]];
  const words = Object.entries(props.words);
  return [...unset, ...words, ["text", "A text of your own"]];
});

function kindOf(value: string | null): string {
  // Without a choice for null, the first word shows, as that is the default.
  if (value === null) {
    const [first = "text"] = Object.keys(props.words);
    return props.unset === undefined ? first : "unset";
  }
  return Object.hasOwn(props.words, value) ? value : "text";
}

const kind = ref(kindOf(model.value));
const text = ref(kind.value === "text" ? (model.value ?? "") : "");
watch([kind, text], () => {
  if (kind.value === "text") {
    model.value = text.value;
    return;
  }
  model.value = kind.value === "unset" ? null : kind.value;
});
</script>

<template>
  <div class="grid gap-4 sm:grid-cols-2">
    <FormField v-slot="field" :label="label" :hint="hint">
      <select v-bind="field" v-model="kind" class="input">
        <option v-for="[value, name] in choices" :key="value" :value="value">
          {{ name }}
        </option>
      </select>
    </FormField>
    <FormField v-if="kind === 'text'" v-slot="field" label="Text">
      <input v-bind="field" v-model="text" class="input" maxlength="255" />
    </FormField>
  </div>
</template>
