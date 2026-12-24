<script setup lang="ts">
import { reactive } from "vue";
import type { SoaInput, Zone, ZoneInput } from "../api/types";
import { mailFromName, nameFromMail } from "../lib/names";
import { defaultTtlHint, soaTimes, timeHint } from "../lib/soa";
import AppDialog from "./AppDialog.vue";
import FormField from "./FormField.vue";

// The form for the SOA record and the default TTL of a zone.
const props = defineProps<{
  zone: Zone;
  save: (change: ZoneInput) => Promise<unknown>;
}>();
defineEmits<{ close: [] }>();

const texts = [
  {
    key: "mname",
    label: "Primary name server",
    hint: "mname. The server where this zone is changed, so usually this one.",
  },
  {
    key: "rname",
    label: "Mail address of the admin",
    hint: "rname. For people who notice a problem with this zone.",
  },
] as const;
const start = {
  ...props.zone.soa,
  rname: mailFromName(props.zone.soa.rname),
  default_ttl: props.zone.default_ttl,
};
const form = reactive({ ...start });

// Send only changes: bindholed accepts unusual values of the zone file if they
// stay the same.
function submit(): Promise<unknown> {
  const soa: Partial<SoaInput> = {};
  for (const { key } of soaTimes) {
    if (form[key] !== start[key]) soa[key] = form[key];
  }
  if (form.mname !== start.mname) soa.mname = form.mname.trim();
  if (form.rname !== start.rname) soa.rname = nameFromMail(form.rname.trim());
  const change: ZoneInput = { soa };
  if (form.default_ttl !== start.default_ttl)
    change.default_ttl = form.default_ttl;
  return props.save(change);
}
</script>

<template>
  <AppDialog
    title="Zone settings"
    button="Save"
    :action="submit"
    @close="$emit('close')"
  >
    <FormField
      v-for="text in texts"
      :key="text.key"
      v-slot="field"
      :label="text.label"
      :hint="text.hint"
    >
      <input
        v-bind="field"
        v-model="form[text.key]"
        class="input name"
        required
        autocomplete="off"
        autocapitalize="none"
        spellcheck="false"
      />
    </FormField>
    <p class="hint">All times are in seconds.</p>
    <div class="grid gap-4 sm:grid-cols-2">
      <FormField
        v-for="time in soaTimes"
        :key="time.key"
        v-slot="field"
        :label="time.label"
        :hint="timeHint(form[time.key], time.hint)"
      >
        <input
          v-bind="field"
          v-model="form[time.key]"
          type="number"
          min="0"
          max="4294967295"
          class="input"
          required
        />
      </FormField>
      <FormField
        v-slot="field"
        label="Default TTL"
        :hint="timeHint(form.default_ttl, defaultTtlHint)"
      >
        <input
          v-bind="field"
          v-model="form.default_ttl"
          type="number"
          min="0"
          max="2147483647"
          class="input"
          required
        />
      </FormField>
    </div>
  </AppDialog>
</template>
