<script setup lang="ts">
import FormField from "./FormField.vue";

// The texts of a TXT record.
defineProps<{ placeholder: string | undefined }>();
const texts = defineModel<string[]>({ required: true });

// People copy texts from zone files, where they have quotes.
const isQuoted = (text: string): boolean => /^\s*".*"\s*$/s.test(text);

function change(index: number, event: Event): void {
  const input = event.target;
  if (!(input instanceof HTMLTextAreaElement)) return;
  texts.value = texts.value.map((text, i) =>
    i === index ? input.value : text,
  );
}
</script>

<template>
  <FormField
    v-for="(text, i) in texts"
    :key="i"
    v-slot="field"
    :label="texts.length > 1 ? `Text ${i + 1}` : 'Text'"
    :hint="
      isQuoted(text)
        ? 'The quotes will be a part of the text. Remove them if they come from a zone file.'
        : undefined
    "
  >
    <textarea
      v-bind="field"
      :value="text"
      class="input name"
      rows="3"
      :placeholder="placeholder"
      spellcheck="false"
      @input="change(i, $event)"
    ></textarea>
  </FormField>
  <div class="flex gap-2">
    <button type="button" class="button" @click="texts = [...texts, '']">
      Add another text
    </button>
    <button
      v-if="texts.length > 1"
      type="button"
      class="button"
      @click="texts = texts.slice(0, -1)"
    >
      Remove the last text
    </button>
  </div>
</template>
