<script setup lang="ts">
import { computed, onMounted, ref } from "vue";
import { useRouter } from "vue-router";
import { api, type ZoneApi } from "../api";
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
import LoadError from "../components/LoadError.vue";
import LockDialog from "../components/LockDialog.vue";
import RecordDialog from "../components/RecordDialog.vue";
import RecordTable, { type LockTarget } from "../components/RecordTable.vue";
import TestRecordDialog from "../components/TestRecordDialog.vue";
import ZoneSettings from "../components/ZoneSettings.vue";
import ZoneSettingsDialog from "../components/ZoneSettingsDialog.vue";
import { addressOf } from "../lib/names";
import { formatData } from "../lib/records";
import { useLoad } from "../lib/task";
import { useAuthStore } from "../stores/auth";
import { useBindStore } from "../stores/bind";
import { useNoticesStore } from "../stores/notices";
import { useZonesStore } from "../stores/zones";

const props = defineProps<{ zone: string }>();
const router = useRouter();
const bind = useBindStore();
const zones = useZonesStore();
const notices = useNoticesStore();
const auth = useAuthStore();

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
const { data: statistics, load: loadStatistics } = useLoad(() =>
  api.getStatistics(),
);
const queries = computed(() => statistics.value?.zones?.[props.zone]);

// The settings come with the results of some checks, and those take a moment.
// Nothing else has to wait for them.
async function load(): Promise<void> {
  void loadSettings();
  void loadStatistics();
  await Promise.all([loadRecords(), loadLocks()]);
}
onMounted(load);

// --- locks ---

const locking = ref<LockTarget>();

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
const table = ref<{ show(id: string): void }>(); // the RecordTable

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
  void bind.load(); // which knows what BIND has to do now
  await load();
  return answer;
}

async function saveRecord(input: RecordInput, via: ZoneApi): Promise<void> {
  const old = editing.value;
  const { id } = await change(
    old
      ? via.replaceRecord(props.zone, old.id, input)
      : via.addRecord(props.zone, input),
  );
  changed.value = id;
  table.value?.show(id);
}

async function removeRecord(via: ZoneApi): Promise<void> {
  await change(via.deleteRecord(props.zone, removing.value!.id));
}

async function changeSelected(
  changes: RecordChange[],
  via: ZoneApi,
): Promise<void> {
  await change(via.changeRecords(props.zone, changes));
}

async function saveSettings(input: ZoneInput): Promise<void> {
  await change(api.updateZone(props.zone, input));
}

async function removeZone(via: ZoneApi): Promise<void> {
  await zones.remove(props.zone, via);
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
        v-if="settings && !auth.isViewer"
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

    <ZoneSettings
      v-if="settings"
      :settings="settings"
      :can-edit="!auth.isViewer"
      @change="dialog = 'settings'"
    />

    <RecordTable
      v-if="records"
      ref="table"
      :zone="zone"
      :records="records"
      :locks="locks ?? []"
      :default-ttl="settings?.default_ttl"
      :changed="changed"
      :apply="changeSelected"
      :can-edit="!auth.isViewer"
      @edit="editing = $event"
      @remove="removing = $event"
      @lock="locking = $event"
    />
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
