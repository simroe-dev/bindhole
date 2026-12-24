<script setup lang="ts">
import { computed, reactive } from "vue";
import type { ZoneApi } from "../api";
import type { DnsRecord, RecordInput } from "../api/types";
import { fullName, isReverse, ownerName } from "../lib/names";
import { formValues, recordData, recordTypes } from "../lib/records";
import { duration } from "../lib/time";
import AppDialog from "./AppDialog.vue";
import FormField from "./FormField.vue";

// Leaves the checks to bindholed, which knows the rules and says what is wrong.
const props = defineProps<{
  zone: string;
  defaultTtl: number | undefined;
  records: DnsRecord[]; // all of the zone
  record: DnsRecord | null; // to change, or null for a new one
  save: (record: RecordInput, via: ZoneApi) => Promise<unknown>;
}>();
defineEmits<{ close: [] }>();

const reverse = isReverse(props.zone);
const form = reactive({
  type: props.record?.type ?? (reverse ? "PTR" : "A"),
  name: props.record?.name ?? "",
  data: [] as string[],
  ttl: props.record?.ttl ?? ("" as const),
});

const fields = computed(() => recordTypes[form.type]!);
function resetData(): void {
  if (props.record?.type !== form.type) {
    form.data = fields.value.map((field) => field.value ?? "");
    return;
  }
  const { data } = props.record;
  form.data = form.type === "TXT" ? [...data] : formValues(form.type, data);
}
resetData();

const name = computed(() => ownerName(form.name.trim(), props.zone));
const nameHint = computed(() => {
  if (name.value) return `In full: ${fullName(name.value, props.zone)}`;
  return reverse
    ? "An address of this network, or the start of the name."
    : `Use @ for ${props.zone} itself.`;
});

// BIND has only one TTL for all records with the same name and type.
const others = computed(() =>
  props.records.filter(
    (r) =>
      r.name.toLowerCase() === name.value.toLowerCase() &&
      r.type === form.type &&
      r.id !== props.record?.id,
  ),
);
const usualTtl = computed(
  () => (props.record ? null : others.value[0]?.ttl) ?? props.defaultTtl,
);
const ttlHint = computed(() => {
  const hints: string[] = [];
  if (form.ttl !== "") hints.push(`${duration(form.ttl)}.`);
  else if (usualTtl.value !== undefined)
    hints.push(`If this is empty: ${duration(usualTtl.value)}.`);
  if (others.value.length > 0)
    hints.push(
      `All ${form.type} records with this name have the same TTL, so this is also for the others.`,
    );
  return hints.join(" ");
});

// People copy texts from zone files, where they have quotes.
const isQuoted = (text: string) => /^\s*".*"\s*$/s.test(text);

function submit(via: ZoneApi): Promise<unknown> {
  const { type } = form;
  return props.save(
    {
      name: name.value,
      type,
      data: type === "TXT" ? form.data : recordData(type, form.data),
      ttl: form.ttl === "" ? null : form.ttl,
    },
    via,
  );
}
</script>

<template>
  <AppDialog
    :title="record ? 'Change record' : 'New record'"
    button="Save"
    :action="submit"
    @close="$emit('close')"
  >
    <div class="grid gap-4 sm:grid-cols-[7rem_1fr]">
      <FormField v-slot="field" label="Type">
        <select
          v-bind="field"
          v-model="form.type"
          class="input"
          @change="resetData"
        >
          <option v-for="(_, type) in recordTypes" :key="type">
            {{ type }}
          </option>
        </select>
      </FormField>
      <FormField
        v-slot="field"
        :label="reverse ? 'Address or name' : 'Name'"
        :hint="nameHint"
      >
        <input
          v-bind="field"
          v-model="form.name"
          class="input name"
          required
          autofocus
          autocomplete="off"
          autocapitalize="none"
          spellcheck="false"
        />
      </FormField>
    </div>

    <template v-if="form.type === 'TXT'">
      <FormField
        v-for="(_, i) in form.data"
        :key="i"
        v-slot="field"
        :label="form.data.length > 1 ? `Text ${i + 1}` : 'Text'"
        :hint="
          isQuoted(form.data[i]!)
            ? 'The quotes will be a part of the text. Remove them if they come from a zone file.'
            : undefined
        "
      >
        <textarea
          v-bind="field"
          v-model="form.data[i]"
          class="input name"
          rows="3"
          :placeholder="fields[0]!.example"
          spellcheck="false"
        ></textarea>
      </FormField>
      <div class="flex gap-2">
        <button type="button" class="button" @click="form.data.push('')">
          Add another text
        </button>
        <button
          v-if="form.data.length > 1"
          type="button"
          class="button"
          @click="form.data.pop()"
        >
          Remove the last text
        </button>
      </div>
    </template>
    <template v-else>
      <FormField
        v-for="(fieldInfo, i) in fields"
        :key="`${form.type} ${i}`"
        v-slot="field"
        :label="fieldInfo.label"
        :hint="fieldInfo.hint"
      >
        <input
          v-bind="field"
          v-model="form.data[i]"
          class="input name"
          :placeholder="fieldInfo.example"
          :list="fieldInfo.options && 'data-options'"
          :required="!fieldInfo.optional"
          autocomplete="off"
          autocapitalize="none"
          spellcheck="false"
        />
        <datalist v-if="fieldInfo.options" id="data-options">
          <option v-for="option in fieldInfo.options" :key="option">
            {{ option }}
          </option>
        </datalist>
      </FormField>
    </template>

    <FormField v-slot="field" label="TTL in seconds" :hint="ttlHint">
      <input
        v-bind="field"
        v-model="form.ttl"
        type="number"
        min="0"
        max="2147483647"
        class="input"
        :placeholder="
          usualTtl === undefined ? 'default of the zone' : String(usualTtl)
        "
      />
    </FormField>
  </AppDialog>
</template>
