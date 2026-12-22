<script setup lang="ts">
import { ref, watch } from "vue";
import type { Listen } from "../api/types";
import AddressList from "./AddressList.vue";
import FormField from "./FormField.vue";

// The addresses and the port of listen-on. If both are empty, it is null. A port
// alone is for all addresses.
defineProps<{ label: string; hint: string }>();
const model = defineModel<Listen | null>({ required: true });

const addresses = ref(model.value?.addresses ?? null);
const port = ref<number | "">(model.value?.port ?? "");
watch([addresses, port], () => {
  model.value =
    addresses.value === null && port.value === ""
      ? null
      : { port: port.value || null, addresses: addresses.value ?? ["any"] };
});
</script>

<template>
  <div
    role="group"
    :aria-label="label"
    class="grid gap-4 sm:grid-cols-[1fr_7rem]"
  >
    <FormField v-slot="field" :label="label" :hint="hint">
      <AddressList v-bind="field" v-model="addresses" />
    </FormField>
    <FormField v-slot="field" label="Port">
      <input
        v-bind="field"
        v-model="port"
        type="number"
        min="1"
        max="65535"
        class="input"
        placeholder="53"
      />
    </FormField>
  </div>
</template>
