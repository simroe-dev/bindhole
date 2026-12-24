<script setup lang="ts">
import { computed, ref, watch } from "vue";
import type { ZoneApi } from "../api";
import type { DnsRecord, RecordChange, RecordLock } from "../api/types";
import { addressOf, fullName } from "../lib/names";
import { formatData } from "../lib/records";
import BulkActions from "./BulkActions.vue";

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
const firstRow = computed(() => page.value * pageSize);
const shown = computed(() =>
  found.value.slice(firstRow.value, firstRow.value + pageSize),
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

const changeable = (r: DnsRecord): boolean => !r.read_only && !r.lock;
// The record whose problem is written out, as a tooltip needs a pointer.
const explained = ref("");
const explain = (id: string): void => {
  explained.value = explained.value === id ? "" : id;
};
const selected = ref(new Set<string>()); // the IDs
// Nothing stays selected that a search or a filter hides.
watch([search, type], () => selected.value.clear());
const selectedRecords = computed(() =>
  props.records.filter((r) => changeable(r) && selected.value.has(r.id)),
);
const onPage = computed(() =>
  shown.value.filter((r) => changeable(r.record)).map((r) => r.record.id),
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

const lockVerb = (r: DnsRecord): string => (r.lock ? "Unlock" : "Lock");
const lockLabel = (r: DnsRecord): string =>
  `${lockVerb(r)} ${r.name} ${r.type}`;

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
    <ul v-if="reserved.length > 0" class="border-b border-line p-3 text-sm">
      <li
        v-for="lock in reserved"
        :key="`${lock.name} ${lock.type}`"
        class="flex flex-wrap items-center gap-2 py-0.5"
      >
        <span class="wrap-anywhere">
          <span class="name">{{ lock.name }} {{ lock.type }}</span>
          is locked and has no records{{
            lock.comment ? `: ${lock.comment}` : ""
          }}
        </span>
        <button
          v-if="canEdit"
          type="button"
          class="button px-2 py-0.5"
          :aria-label="`Unlock ${lock.name} ${lock.type}`"
          @click="$emit('lock', { ...lock, lock })"
        >
          Unlock
        </button>
      </li>
    </ul>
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
          <tr
            v-for="{ record, data, address } in shown"
            :key="record.id"
            :class="{ 'bg-raised': record.id === changed }"
          >
            <td v-if="canEdit" class="w-0">
              <input
                v-if="changeable(record)"
                type="checkbox"
                class="scroll-mb-32"
                :aria-label="`Select ${record.name} ${record.type} ${data}`"
                :checked="selected.has(record.id)"
                @change="toggle([record.id])"
              />
            </td>
            <td class="name min-w-32 sm:min-w-44">
              {{ record.name }}
              <button
                v-if="record.problem"
                type="button"
                class="cursor-help align-text-bottom text-bad"
                :title="record.problem"
                :aria-label="`Problem with ${record.name} ${record.type}: ${record.problem}`"
                :aria-expanded="explained === record.id"
                @click="explain(record.id)"
              >
                <svg
                  viewBox="0 0 16 16"
                  class="size-4"
                  fill="currentColor"
                  aria-hidden="true"
                >
                  <path
                    fill-rule="evenodd"
                    d="M8 1 15.5 14.5H.5ZM7.25 6v4h1.5V6Zm0 5.25v1.5h1.5v-1.5Z"
                  />
                </svg>
              </button>
              <span
                v-if="record.problem && explained === record.id"
                class="block font-sans text-bad"
              >
                {{ record.problem }}
              </span>
              <span v-if="address" class="hint block font-sans">
                {{ address }}
              </span>
              <span v-if="record.lock" class="hint block font-sans">
                Locked{{
                  record.lock.comment ? `: ${record.lock.comment}` : ""
                }}
              </span>
            </td>
            <td>{{ record.type }}</td>
            <td class="name min-w-48">
              <span class="line-clamp-3" :title="data">{{ data }}</span>
            </td>
            <td class="whitespace-nowrap">
              <template v-if="record.ttl !== null">{{ record.ttl }}</template>
              <span v-else class="text-muted">default</span>
            </td>
            <td v-if="canEdit" class="text-right whitespace-nowrap">
              <span v-if="record.read_only" class="text-muted">
                read-only
              </span>
              <template v-if="changeable(record)">
                <button
                  type="button"
                  class="button px-2 py-0.5"
                  :aria-label="`Change ${record.name} ${record.type}`"
                  @click="$emit('edit', record)"
                >
                  Change
                </button>
                <button
                  type="button"
                  class="button ml-1 px-2 py-0.5 text-bad"
                  :aria-label="`Delete ${record.name} ${record.type}`"
                  @click="$emit('remove', record)"
                >
                  Delete
                </button>
              </template>
              <button
                v-if="record.lock || !record.read_only"
                type="button"
                class="button ml-1 px-2 py-0.5"
                :aria-label="lockLabel(record)"
                @click="$emit('lock', record)"
              >
                {{ lockVerb(record) }}
              </button>
            </td>
          </tr>
          <tr v-if="found.length === 0">
            <td :colspan="canEdit ? 6 : 4" class="text-muted">
              No record fits.
            </td>
          </tr>
        </tbody>
      </table>
    </div>
    <div
      v-if="found.length > pageSize"
      class="flex items-center justify-end gap-2 border-t border-line p-3 text-sm"
    >
      <span class="text-muted">
        {{ firstRow + 1 }} to {{ firstRow + shown.length }} of
        {{ found.length }}
      </span>
      <button
        type="button"
        class="button scroll-mb-32"
        :disabled="page === 0"
        @click="page--"
      >
        Previous
      </button>
      <button
        type="button"
        class="button scroll-mb-32"
        :disabled="firstRow + pageSize >= found.length"
        @click="page++"
      >
        Next
      </button>
    </div>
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
