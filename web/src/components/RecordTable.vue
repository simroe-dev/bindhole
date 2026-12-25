<script setup lang="ts">
import { computed, ref, watch } from "vue";
import type { ZoneApi } from "../api";
import type { DnsRecord, RecordChange, RecordLock } from "../api/types";
import { addressOf, fullName } from "../lib/names";
import { formatData, isChangeable } from "../lib/records";
import BulkActions from "./BulkActions.vue";
import RecordRow from "./RecordRow.vue";
import ReservedLocks from "./ReservedLocks.vue";
import TablePages from "./TablePages.vue";

/** The records of one name and type that a lock is about. */
export interface LockTarget {
  name: string;
  type: string;
  lock?: RecordLock;
}

const props = defineProps<{
  zone: string;
  records: DnsRecord[];
  locks: RecordLock[];
  defaultTtl?: number;
  changed: string; // the ID of the record that stands out
  apply: (changes: RecordChange[], via: ZoneApi) => Promise<void>;
  canEdit: boolean; // a viewer only looks
}>();
defineEmits<{
  edit: [record: DnsRecord | null]; // null for a new record
  remove: [record: DnsRecord];
  lock: [target: LockTarget];
}>();

const pageSize = 100;
const search = ref("");
const type = ref("");
const page = ref(0);
watch([search, type], () => (page.value = 0), { flush: "sync" });

const rows = computed(() =>
  props.records.map((record) => {
    const data = formatData(record);
    const address = addressOf(fullName(record.name, props.zone)) ?? "";
    const text = `${record.name} ${address} ${data}`.toLowerCase();
    return { record, data, address, text };
  }),
);
const types = computed(() =>
  [...new Set(props.records.map((r) => r.type))].toSorted(),
);
const found = computed(() => {
  const text = search.value.trim().toLowerCase();
  return rows.value.filter(
    (row) =>
      row.text.includes(text) &&
      (type.value === "" || row.record.type === type.value),
  );
});
const shown = computed(() =>
  found.value.slice(page.value * pageSize, (page.value + 1) * pageSize),
);

// The last page can lose its records, by a deletion here or somewhere else.
watch(
  () => found.value.length,
  (count) => {
    const lastPage = Math.max(0, Math.ceil(count / pageSize) - 1);
    page.value = Math.min(page.value, lastPage);
  },
);

// --- several records at once ---

// The record whose problem is written out, as a tooltip needs a pointer.
const explained = ref("");
const explain = (id: string): void => {
  explained.value = explained.value === id ? "" : id;
};
const selected = ref(new Set<string>()); // the IDs
// Nothing stays selected that a search or a filter hides.
watch([search, type], () => selected.value.clear());
const selectedRecords = computed(() =>
  props.records.filter((r) => isChangeable(r) && selected.value.has(r.id)),
);
const onPage = computed(() =>
  shown.value.filter((r) => isChangeable(r.record)).map((r) => r.record.id),
);
const selectedOnPage = computed(
  () => onPage.value.filter((id) => selected.value.has(id)).length,
);

function toggle(ids: string[]): void {
  const all = ids.every((id) => selected.value.has(id));
  for (const id of ids) {
    if (all) {
      selected.value.delete(id);
    } else {
      selected.value.add(id);
    }
  }
}

async function changeSelected(
  changes: RecordChange[],
  via: ZoneApi,
): Promise<void> {
  await props.apply(changes, via);
  selected.value.clear();
}

// --- locks ---

// Locks of names without records, which no row can show.
const reserved = computed(() =>
  props.locks.filter(
    ({ name, type }) =>
      !props.records.some((r) => r.lock?.name === name && r.lock.type === type),
  ),
);

/** Makes sure that people see the record that they have added or changed. */
function show(id: string): void {
  const index = () => found.value.findIndex((row) => row.record.id === id);
  if (index() < 0) search.value = type.value = "";
  page.value = Math.max(0, Math.floor(index() / pageSize));
}
defineExpose({ show });
</script>

<template>
  <section class="panel p-0">
    <div class="flex flex-wrap items-center gap-2 border-b border-line p-3">
      <h2 class="mr-auto px-1">Records</h2>
      <input
        v-model="search"
        type="search"
        class="input w-auto"
        placeholder="Search"
        aria-label="Search in names and data"
      />
      <select v-model="type" class="input w-auto" aria-label="Type of record">
        <option value="">All types</option>
        <option v-for="t in types" :key="t">{{ t }}</option>
      </select>
      <button
        v-if="canEdit"
        type="button"
        class="button button-primary"
        @click="$emit('edit', null)"
      >
        New record
      </button>
    </div>
    <ReservedLocks
      :locks="reserved"
      :can-edit="canEdit"
      @unlock="$emit('lock', { ...$event, lock: $event })"
    />
    <!-- Without "relative", the hidden header would make the whole page wide. -->
    <div class="relative overflow-x-auto">
      <table class="table">
        <thead>
          <tr>
            <th v-if="canEdit" class="w-0">
              <input
                type="checkbox"
                class="scroll-mb-32"
                aria-label="Select all records on this page"
                :checked="onPage.length > 0 && selectedOnPage === onPage.length"
                :indeterminate="
                  selectedOnPage > 0 && selectedOnPage < onPage.length
                "
                :disabled="onPage.length === 0"
                @change="toggle(onPage)"
              />
            </th>
            <th>Name</th>
            <th>Type</th>
            <th>Data</th>
            <th>TTL</th>
            <th v-if="canEdit"><span class="sr-only">Actions</span></th>
          </tr>
        </thead>
        <tbody>
          <RecordRow
            v-for="{ record, data, address } in shown"
            :key="record.id"
            :record="record"
            :data="data"
            :address="address"
            :can-edit="canEdit"
            :changed="record.id === changed"
            :selected="selected.has(record.id)"
            :explained="explained === record.id"
            @select="toggle([record.id])"
            @explain="explain(record.id)"
            @edit="$emit('edit', record)"
            @remove="$emit('remove', record)"
            @lock="$emit('lock', record)"
          />
          <tr v-if="found.length === 0">
            <td :colspan="canEdit ? 6 : 4" class="text-muted">
              No record fits.
            </td>
          </tr>
        </tbody>
      </table>
    </div>
    <TablePages
      v-model:page="page"
      :total="found.length"
      :size="pageSize"
      :shown="shown.length"
    />
    <!-- At the end of the card, so that no row moves when it appears. -->
    <BulkActions
      v-if="canEdit"
      :records="selectedRecords"
      :default-ttl="defaultTtl"
      :apply="changeSelected"
      @clear="selected.clear()"
    />
  </section>
</template>
