<script setup lang="ts">
import { ref } from "vue";

// A list of addresses, with one on each line. Without any, it is null, which means
// the default of BIND. An empty list in named.conf is not that, it fits nobody.
const model = defineModel<string[] | null>({ required: true });
const text = ref(
  model.value?.length === 0 ? "none" : (model.value?.join("\n") ?? ""),
);

function read(): void {
  const lines = text.value.split("\n").map((line) => line.trim());
  const list = lines.filter((line) => line !== "");
  model.value = list.length > 0 ? list : null;
}
</script>

<template>
  <textarea
    v-model="text"
    class="input name"
    :rows="Math.max(2, text.split('\n').length)"
    autocapitalize="none"
    spellcheck="false"
    @input="read"
  ></textarea>
</template>
