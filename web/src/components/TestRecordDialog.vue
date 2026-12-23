<script setup lang="ts">
import { computed, ref } from "vue";
import { api } from "../api";
import type { Answer } from "../api/types";
import { summary } from "../lib/answer";
import { recordTypes } from "../lib/records";
import AppDialog from "./AppDialog.vue";
import FormField from "./FormField.vue";

const props = defineProps<{ zone: string }>();
defineEmits<{ close: [] }>();

const types = [...Object.keys(recordTypes), "SOA"].toSorted();
const name = ref("@");
const type = ref("A");
const answer = ref<Answer>();
// With records, named sends no others that matter.
const shown = computed(() => {
  const last = answer.value;
  if (last === undefined) return [];
  return last.records.length > 0 ? last.records : last.authority;
});

async function ask(): Promise<void> {
  answer.value = undefined; // the old one must not look like the new one
  answer.value = await api.testRecord(
    props.zone,
    name.value.trim(),
    type.value,
  );
}
</script>

<template>
  <AppDialog
    title="Test a record"
    button="Test"
    cancel="Close"
    keep
    :action="ask"
    @close="$emit('close')"
  >
    <p class="text-sm">
      Asks BIND what it answers right now. Changes that are saved but not
      applied are not in it yet.
    </p>
    <div class="grid gap-4 sm:grid-cols-[1fr_8rem]">
      <FormField
        v-slot="field"
        label="Name"
        hint="In this zone, or @ for the zone itself."
      >
        <input
          v-bind="field"
          v-model="name"
          class="input"
          autocomplete="off"
          autofocus
        />
      </FormField>
      <FormField v-slot="field" label="Type">
        <select v-bind="field" v-model="type" class="input">
          <option v-for="t in types" :key="t">{{ t }}</option>
        </select>
      </FormField>
    </div>
    <div v-if="answer" role="status" class="space-y-2 text-sm">
      <p>{{ summary(answer) }}</p>
      <ul v-if="shown.length > 0" class="name space-y-1">
        <li v-for="(r, i) in shown" :key="i" class="wrap-anywhere">
          {{ r.name }} {{ r.ttl }} {{ r.type }} {{ r.data }}
        </li>
      </ul>
      <p class="hint">Asked {{ answer.server }}.</p>
    </div>
  </AppDialog>
</template>
