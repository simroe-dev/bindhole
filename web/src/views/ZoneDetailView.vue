<script setup lang="ts">
import { computed, onMounted, ref, watch } from "vue";
import { useRouter } from "vue-router";
import { api } from "../api";
import { ApiError } from "../api/client";
import type {
  DnsRecord,
  RecordChange,
  RecordInput,
  RecordLock,
  ZoneInput,
} from "../api/types";
import AlertBox from "../components/AlertBox.vue";
import AppDialog from "../components/AppDialog.vue";
import BulkActions from "../components/BulkActions.vue";
import LoadError from "../components/LoadError.vue";
import LockDialog from "../components/LockDialog.vue";
import RecordDialog from "../components/RecordDialog.vue";
import TestRecordDialog from "../components/TestRecordDialog.vue";
import ZoneSettingsDialog from "../components/ZoneSettingsDialog.vue";
import { addressOf, fullName, mailFromName } from "../lib/names";
import { formatData } from "../lib/records";
import { useLoad } from "../lib/task";
import { duration } from "../lib/time";
import { useBindStore } from "../stores/bind";
import { useNoticesStore } from "../stores/notices";
import { useZonesStore } from "../stores/zones";

const props = defineProps<{ zone: string }>();
const router = useRouter();
const bind = useBindStore();
const zones = useZonesStore();
const notices = useNoticesStore();

const {
  data: settings,
  error: settingsError,
  load: loadSettings,
} = useLoad(() => api.getZone(props.zone));
const {
  data: records,
  error: recordsError,
  load: loadRecords,
} = useLoad(() => api.listRecords(props.zone));
const {
  data: locks,
  error: locksError,
  load: loadLocks,
} = useLoad(() => api.listLocks(props.zone));

// Only for a line at the top, so a failure here needs no message.
const { data: statistics, load: loadStatistics } = useLoad(api.getStatistics);
const queries = computed(() => statistics.value?.zones?.[props.zone]);

// The settings come with the results of some checks, and those take a moment.
// Nothing else has to wait for them.
async function load(): Promise<void> {
  void loadSettings();
  void loadStatistics();
  await Promise.all([loadRecords(), loadLocks()]);
}
onMounted(load);

// --- the list of records ---

const pageSize = 100;
const search = ref("");
const type = ref("");
const page = ref(0);
watch([search, type], () => (page.value = 0), { flush: "sync" });

const rows = computed(() =>
  (records.value ?? []).map((record) => {
    const data = formatData(record);
    const address = addressOf(fullName(record.name, props.zone)) ?? "";
    const text = `${record.name} ${address} ${data}`.toLowerCase();
    return { record, data, address, text };
  }),
);
const types = computed(() =>
  [...new Set(records.value?.map((r) => r.type))].toSorted(),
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
const selected = ref(new Set<string>()); // the IDs
// Nothing stays selected that a search or a filter hides.
watch([search, type], () => selected.value.clear());
const selectedRecords = computed(() =>
  (records.value ?? []).filter(
    (r) => changeable(r) && selected.value.has(r.id),
  ),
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

// --- locks ---

// The records of one name and type that the lock dialog is about.
const locking = ref<{ name: string; type: string; lock?: RecordLock }>();

const lockVerb = (r: DnsRecord): string => (r.lock ? "Unlock" : "Lock");
const lockLabel = (r: DnsRecord): string =>
  `${lockVerb(r)} ${r.name} ${r.type}`;

// Locks of names without records, which no row can show.
const reserved = computed(() =>
  (locks.value ?? []).filter(
    ({ name, type }) =>
      !records.value?.some(
        (r) => r.lock?.name === name && r.lock.type === type,
      ),
  ),
);

async function addLock(lock: RecordLock): Promise<void> {
  await reloadIfStale(api.lockRecords(props.zone, lock));
  await load();
}

async function removeLock(lock: RecordLock): Promise<void> {
  await reloadIfStale(api.unlockRecords(props.zone, lock));
  await load();
}

// --- changes ---

const dialog = ref<"settings" | "delete" | "test">();
const editing = ref<DnsRecord | null>(); // null for a new record
const removing = ref<DnsRecord>();
const changed = ref(""); // the ID of the last record that was added or changed

// Errors that say someone else was faster, so the page is out of date.
const staleErrors = new Set([
  "record_not_found",
  "record_locked",
  "lock_exists",
  "lock_not_found",
]);

async function reloadIfStale<T>(request: Promise<T>): Promise<T> {
  try {
    return await request;
  } catch (e) {
    if (e instanceof ApiError && staleErrors.has(e.key)) void load();
    throw e;
  }
}

/** All changes of this zone go through here, so that nothing stays stale. */
async function change<T>(request: Promise<T>): Promise<T> {
  const answer = await reloadIfStale(request);
  bind.changed("reload");
  await load();
  return answer;
}

async function saveRecord(input: RecordInput): Promise<void> {
  const old = editing.value;
  const { id } = await change(
    old
      ? api.replaceRecord(props.zone, old.id, input)
      : api.addRecord(props.zone, input),
  );
  changed.value = id;
  // Make sure that people see what they have done.
  const index = () => found.value.findIndex((row) => row.record.id === id);
  if (index() < 0) search.value = type.value = "";
  page.value = Math.max(0, Math.floor(index() / pageSize));
}

async function removeRecord(): Promise<void> {
  await change(api.deleteRecord(props.zone, removing.value!.id));
}

async function changeSelected(changes: RecordChange[]): Promise<void> {
  await change(api.changeRecords(props.zone, changes));
  selected.value.clear();
}

async function saveSettings(input: ZoneInput): Promise<void> {
  await change(api.updateZone(props.zone, input));
}

async function removeZone(): Promise<void> {
  await zones.remove(props.zone);
  notices.add(`The zone ${props.zone} is deleted.`);
  await router.push({ name: "zones" });
}
</script>

<template>
  <div class="mb-6 flex flex-wrap items-start justify-between gap-2">
    <div>
      <p class="text-sm"><RouterLink to="/zones">Zones</RouterLink></p>
      <h1>{{ zone }}</h1>
      <p v-if="addressOf(zone)" class="hint">{{ addressOf(zone) }}</p>
      <p v-if="queries" class="hint">
        {{ queries.queries }} queries since BIND started,
        {{ queries.nxdomain }} of them for names that do not exist
      </p>
    </div>
    <div class="flex flex-wrap gap-2">
      <RouterLink
        :to="{ name: 'history', params: { zone } }"
        class="button text-ink hover:no-underline"
      >
        History
      </RouterLink>
      <RouterLink
        :to="{ name: 'queries', query: { zone } }"
        class="button text-ink hover:no-underline"
      >
        Queries
      </RouterLink>
      <a
        v-if="settings"
        :href="api.zoneFileUrl(zone)"
        class="button text-ink hover:no-underline"
        download
      >
        Export
      </a>
      <button
        v-if="settings"
        type="button"
        class="button"
        @click="dialog = 'test'"
      >
        Test a record
      </button>
      <button
        v-if="settings"
        type="button"
        class="button button-danger"
        @click="dialog = 'delete'"
      >
        Delete zone
      </button>
    </div>
  </div>

  <div class="space-y-6">
    <LoadError
      :error="recordsError || settingsError || locksError"
      @retry="load()"
    />
    <AlertBox v-if="settings && settings.warnings.length > 0" kind="warn">
      <p v-for="warning in settings.warnings" :key="warning">{{ warning }}</p>
    </AlertBox>

    <section v-if="settings" class="panel">
      <div class="mb-4 flex items-center justify-between gap-2">
        <h2>Settings</h2>
        <button type="button" class="button" @click="dialog = 'settings'">
          Change
        </button>
      </div>
      <dl class="grid grid-cols-2 gap-4 text-sm sm:grid-cols-4">
        <div class="col-span-2">
          <dt class="text-muted">Primary name server</dt>
          <dd class="name">{{ settings.soa.mname }}</dd>
        </div>
        <div class="col-span-2">
          <dt class="text-muted">Mail address of the admin</dt>
          <dd class="name">{{ mailFromName(settings.soa.rname) }}</dd>
        </div>
        <div>
          <dt class="text-muted">Refresh</dt>
          <dd>{{ duration(settings.soa.refresh) }}</dd>
        </div>
        <div>
          <dt class="text-muted">Retry</dt>
          <dd>{{ duration(settings.soa.retry) }}</dd>
        </div>
        <div>
          <dt class="text-muted">Expire</dt>
          <dd>{{ duration(settings.soa.expire) }}</dd>
        </div>
        <div>
          <dt class="text-muted">Negative TTL</dt>
          <dd>{{ duration(settings.soa.minimum) }}</dd>
        </div>
        <div>
          <dt class="text-muted">Default TTL</dt>
          <dd>{{ duration(settings.default_ttl) }}</dd>
        </div>
        <div>
          <dt class="text-muted">Serial</dt>
          <dd>{{ settings.soa.serial }}</dd>
        </div>
        <div class="col-span-2">
          <dt class="text-muted">File</dt>
          <dd class="name">{{ settings.file }}</dd>
        </div>
      </dl>
    </section>

    <section v-if="records" class="panel p-0">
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
          type="button"
          class="button button-primary"
          @click="editing = null"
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
            type="button"
            class="button px-2 py-0.5"
            :aria-label="`Unlock ${lock.name} ${lock.type}`"
            @click="locking = { ...lock, lock }"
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
              <th class="w-0">
                <input
                  type="checkbox"
                  class="scroll-mb-32"
                  aria-label="Select all records on this page"
                  :checked="
                    onPage.length > 0 && selectedOnPage === onPage.length
                  "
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
              <th><span class="sr-only">Actions</span></th>
            </tr>
          </thead>
          <tbody>
            <tr
              v-for="{ record, data, address } in shown"
              :key="record.id"
              :class="{ 'bg-raised': record.id === changed }"
            >
              <td class="w-0">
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
              <td class="text-right whitespace-nowrap">
                <span v-if="record.read_only" class="text-muted">
                  read-only
                </span>
                <template v-if="changeable(record)">
                  <button
                    type="button"
                    class="button px-2 py-0.5"
                    :aria-label="`Change ${record.name} ${record.type}`"
                    @click="editing = record"
                  >
                    Change
                  </button>
                  <button
                    type="button"
                    class="button ml-1 px-2 py-0.5 text-bad"
                    :aria-label="`Delete ${record.name} ${record.type}`"
                    @click="removing = record"
                  >
                    Delete
                  </button>
                </template>
                <button
                  v-if="record.lock || !record.read_only"
                  type="button"
                  class="button ml-1 px-2 py-0.5"
                  :aria-label="lockLabel(record)"
                  @click="locking = record"
                >
                  {{ lockVerb(record) }}
                </button>
              </td>
            </tr>
            <tr v-if="found.length === 0">
              <td colspan="6" class="text-muted">No record fits.</td>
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
        :records="selectedRecords"
        :default-ttl="settings?.default_ttl"
        :apply="changeSelected"
        @clear="selected.clear()"
      />
    </section>
    <p v-else-if="!recordsError" class="text-muted">Loading…</p>
  </div>

  <RecordDialog
    v-if="editing !== undefined"
    :zone="zone"
    :default-ttl="settings?.default_ttl"
    :records="records ?? []"
    :record="editing"
    :save="saveRecord"
    @close="editing = undefined"
  />
  <AppDialog
    v-if="removing"
    title="Delete this record?"
    button="Delete"
    danger
    :action="removeRecord"
    @close="removing = undefined"
  >
    <p class="name">
      {{ removing.name }} {{ removing.type }} {{ formatData(removing) }}
    </p>
  </AppDialog>
  <LockDialog
    v-if="locking"
    :name="locking.name"
    :type="locking.type"
    :current="locking.lock"
    :add="addLock"
    :remove="removeLock"
    @close="locking = undefined"
  />
  <TestRecordDialog
    v-if="dialog === 'test'"
    :zone="zone"
    @close="dialog = undefined"
  />
  <ZoneSettingsDialog
    v-if="dialog === 'settings' && settings"
    :zone="settings"
    :save="saveSettings"
    @close="dialog = undefined"
  />
  <AppDialog
    v-if="dialog === 'delete'"
    :title="`Delete the zone ${zone}?`"
    button="Delete"
    danger
    :action="removeZone"
    @close="dialog = undefined"
  >
    <p class="text-sm">
      This also deletes its {{ records?.length }} records. You can restore the
      zone from the list of deleted zones.
    </p>
  </AppDialog>
</template>
