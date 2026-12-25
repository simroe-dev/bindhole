<script setup lang="ts">
import FormField from "./FormField.vue";

// The name server of a new zone, and the addresses of those in the zone.
defineProps<{
  reverse: boolean;
  hint: string;
  required: boolean; // no usual ones come with the zone
  needingAddress: string[];
}>();
const server = defineModel<string>("server", { required: true });
// By name server.
const addresses = defineModel<Record<string, string>>("addresses", {
  required: true,
});

function setAddress(name: string, event: Event): void {
  const input = event.target;
  if (!(input instanceof HTMLInputElement)) return;
  addresses.value = { ...addresses.value, [name]: input.value };
}
</script>

<template>
  <FormField v-slot="field" label="Name server" :hint="hint">
    <input
      v-bind="field"
      v-model="server"
      class="input name"
      :placeholder="reverse ? 'ns1.example.com.' : 'ns1'"
      :required="required"
      autocomplete="off"
      autocapitalize="none"
      spellcheck="false"
    />
  </FormField>
  <FormField
    v-for="name in needingAddress"
    :key="name"
    v-slot="field"
    :label="
      needingAddress.length > 1
        ? `Address of ${name}`
        : 'Address of the name server'
    "
    hint="IPv4 or IPv6. You can add more of them later."
  >
    <input
      v-bind="field"
      :value="addresses[name]"
      class="input name"
      placeholder="192.0.2.1"
      required
      autocomplete="off"
      autocapitalize="none"
      spellcheck="false"
      @input="setAddress(name, $event)"
    />
  </FormField>
</template>
