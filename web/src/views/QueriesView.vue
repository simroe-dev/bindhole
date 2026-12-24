<script setup lang="ts">
import { computed, onMounted, watch } from "vue";
import { useRouter } from "vue-router";
import { api } from "../api";
import AlertBox from "../components/AlertBox.vue";
import FormField from "../components/FormField.vue";
import LoadError from "../components/LoadError.vue";
import QueryChart from "../components/QueryChart.vue";
import { useLoad, useTask } from "../lib/task";
import { useAuthStore } from "../stores/auth";
import { useZonesStore } from "../stores/zones";

const props = defineProps<{ zone: string }>(); // "" for all of them
const router = useRouter();
const zones = useZonesStore();
const auth = useAuthStore();

const {
  data: log,
  error: logError,
  load: loadLog,
} = useLoad(() => api.getQueryLog(props.zone));
const {
  data: statistics,
  error: statisticsError,
  load: loadStatistics,
} = useLoad(() => api.getStatistics(props.zone));

async function load(): Promise<void> {
  await Promise.all([loadLog(), loadStatistics()]);
}
onMounted(() => {
  void zones.load();
  void load();
});
watch(() => props.zone, load);

const toggle = useTask(async (enabled: boolean) => {
  // A failure can come after the change, so show what there is now.
  try {
    await api.setQueryLog(enabled);
  } finally {
    await loadLog();
  }
});

// The zone of a link need not be in the list, such as a deleted one.
const names = computed(() => {
  const list = (zones.zones ?? []).map((z) => z.name);
  return !props.zone || list.includes(props.zone)
    ? list
    : [...list, props.zone];
});

function choose(event: Event): void {
  if (event.target instanceof HTMLSelectElement) {
    const zone = event.target.value;
    void router.replace({ name: "queries", query: zone ? { zone } : {} });
  }
}

// The log goes back a day, so the time of day says enough.
const clock = (time: string): string => new Date(time).toLocaleTimeString();
</script>

<template>
  <h1 class="mb-6">Queries</h1>
  <div class="space-y-6">
    <LoadError :error="logError || statisticsError" @retry="load()" />

    <section v-if="log" class="panel space-y-2">
      <div class="flex flex-wrap items-center justify-between gap-2">
        <h2>The query log is {{ log.enabled ? "on" : "off" }}</h2>
        <button
          v-if="!auth.isViewer"
          type="button"
          class="button"
          :aria-disabled="toggle.busy.value"
          @click="toggle.run(!log.enabled)"
        >
          {{ log.enabled ? "Turn off the log" : "Turn on the log" }}
        </button>
      </div>
      <p class="hint">
        BIND writes each query, with the address of the client, to the journal
        of the system. A logging configuration of your own can send them
        elsewhere, and then this page shows none.
      </p>
      <AlertBox v-if="toggle.error.value">{{ toggle.error.value }}</AlertBox>
      <AlertBox v-if="log.error">{{ log.error }}</AlertBox>
    </section>

    <div class="flex flex-wrap items-end gap-3">
      <FormField v-slot="field" label="Zone" class="grow sm:max-w-xs">
        <select v-bind="field" class="input" :value="zone" @change="choose">
          <option value="">All zones</option>
          <option v-for="name in names" :key="name" :value="name">
            {{ name }}
          </option>
        </select>
      </FormField>
      <button type="button" class="button" @click="load()">Refresh</button>
    </div>

    <QueryChart v-if="statistics?.enabled" :points="statistics.history" />

    <p v-if="!log && !logError" class="text-muted">Loading…</p>
    <template v-else-if="log">
      <div class="panel overflow-x-auto p-0">
        <table class="table">
          <thead>
            <tr>
              <th>Time</th>
              <th>Name</th>
              <th>Type</th>
              <th>Client</th>
              <th>Flags</th>
            </tr>
          </thead>
          <tbody>
            <tr v-for="(query, i) in log.queries" :key="i">
              <td class="whitespace-nowrap">{{ clock(query.time) }}</td>
              <td class="name min-w-44">{{ query.name }}</td>
              <td>{{ query.type }}</td>
              <td class="name whitespace-nowrap">{{ query.client }}</td>
              <td class="name whitespace-nowrap">{{ query.flags }}</td>
            </tr>
            <tr v-if="log.queries.length === 0">
              <td colspan="5" class="text-muted">
                The journal has no queries of the last 24 hours.
              </td>
            </tr>
          </tbody>
        </table>
      </div>
      <p class="hint">
        At most the 200 newest of the last 24 hours. Flags as BIND writes them:
        + asks for recursion, E(0) uses EDNS, T came over TCP, D wants DNSSEC.
      </p>
    </template>
  </div>
</template>
