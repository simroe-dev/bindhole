<script setup lang="ts">
import { computed, ref } from "vue";
import type { ZoneApi } from "../api";
import type { DnsRecord, RecordChange } from "../api/types";
import { formatData } from "../lib/records";
import { duration } from "../lib/time";
import AppDialog from "./AppDialog.vue";
import FormField from "./FormField.vue";

// Actions on several records: bindholed makes each one change of the zone, all
// of it or nothing.
const props = defineProps<{
  records: DnsRecord[]; // the selected ones
  defaultTtl: number | undefined;
  apply: (changes: RecordChange[], via: ZoneApi) => Promise<unknown>;
}>();
defineEmits<{ clear: [] }>();

const dialog = ref<"delete" | "ttl">();
// What the open dialog is about. The selection changes while its action runs.
const chosen = ref<DnsRecord[]>([]);
const ttl = ref<number | "">("");

const counted = (list: DnsRecord[]): string =>
  list.length === 1 ? "1 record" : `${list.length} records`;

const ttlHint = computed(() => {
  const usual =
    props.defaultTtl === undefined ? "" : `, ${duration(props.defaultTtl)}`;
  return `Empty for the default of the zone${usual}. Records with the same name and type share one TTL, so this is also for those that are not selected.`;
});

function ask(what: "delete" | "ttl"): void {
  chosen.value = props.records;
  // With the TTL that they share in the field, "Save" alone changes nothing.
  const [first] = props.records;
  const shared = props.records.every((r) => r.ttl === first?.ttl);
  ttl.value = (shared ? first?.ttl : null) ?? "";
  dialog.value = what;
}

function remove(via: ZoneApi): Promise<unknown> {
  const changes = chosen.value.map(({ id }): RecordChange => ({
    action: "delete",
    id,
  }));
  return props.apply(changes, via);
}

function saveTtl(via: ZoneApi): Promise<unknown> {
  const value = ttl.value === "" ? null : ttl.value;
  const changes = chosen.value.map(
    ({ id, name, type, data }): RecordChange => ({
      action: "replace",
      id,
      record: { name, type, data, ttl: value },
    }),
  );
  return props.apply(changes, via);
}
</script>

<template>
  <!-- Sticky, so that it is in reach anywhere in a long list. -->
  <div
    v-if="records.length > 0"
    class="sticky bottom-0 flex flex-wrap items-center gap-2 rounded-b-lg border-t border-edge bg-panel p-3 text-sm"
  >
    <span class="mr-auto px-1">{{ counted(records) }} selected</span>
    <button type="button" class="button" @click="ask('ttl')">Change TTL</button>
    <button type="button" class="button text-bad" @click="ask('delete')">
      Delete selected
    </button>
    <button type="button" class="button" @click="$emit('clear')">
      Clear selection
    </button>
  </div>

  <AppDialog
    v-if="dialog === 'delete'"
    :title="`Delete ${counted(chosen)}?`"
    button="Delete"
    danger
    :action="remove"
    @close="dialog = undefined"
  >
    <ul class="name max-h-60 overflow-y-auto">
      <li v-for="record in chosen" :key="record.id">
        {{ record.name }} {{ record.type }} {{ formatData(record) }}
      </li>
    </ul>
    <p v-if="chosen.length > 1" class="text-sm">
      They are deleted in one change: all of them, or none.
    </p>
  </AppDialog>

  <AppDialog
    v-if="dialog === 'ttl'"
    :title="`Change the TTL of ${counted(chosen)}`"
    button="Save"
    :action="saveTtl"
    @close="dialog = undefined"
  >
    <FormField v-slot="field" label="TTL in seconds" :hint="ttlHint">
      <input
        v-bind="field"
        v-model="ttl"
        type="number"
        min="0"
        max="2147483647"
        class="input"
        autofocus
      />
    </FormField>
  </AppDialog>
</template>
