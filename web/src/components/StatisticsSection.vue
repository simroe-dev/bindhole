<script setup lang="ts">
import { computed } from "vue";
import { api } from "../api";
import type { Statistics } from "../api/types";
import { useTask } from "../lib/task";
import { dateTime } from "../lib/time";
import { useAuthStore } from "../stores/auth";
import AlertBox from "./AlertBox.vue";
import QueryChart from "./QueryChart.vue";
import StatBox from "./StatBox.vue";

const props = defineProps<{
  statistics?: Statistics;
  reload: () => Promise<void>;
}>();
const auth = useAuthStore();

const toggle = useTask(async (enabled: boolean) => {
  // A failure can come after the change, so show what there is now.
  try {
    await api.setStatistics(enabled);
  } finally {
    await props.reload();
  }
});

const counts = computed(() =>
  props.statistics?.zones ? props.statistics : undefined,
);
const largestFirst = (map: Record<string, number>): [string, number][] =>
  Object.entries(map).toSorted((a, b) => b[1] - a[1]);
const busiest = computed(() =>
  Object.entries(counts.value?.zones ?? {})
    .toSorted((a, b) => b[1].queries - a[1].queries)
    .slice(0, 10),
);
const lastDay = computed(() =>
  (props.statistics?.history ?? []).reduce((sum, p) => sum + p.queries, 0),
);
// NXDOMAIN is the answer that a name does not exist.
const notFound = computed(() => {
  const responses = counts.value?.responses ?? {};
  const all = Object.values(responses).reduce((sum, n) => sum + n, 0);
  const missing = responses["NXDOMAIN"] ?? 0;
  return { missing, share: all ? Math.round((100 * missing) / all) : 0 };
});
</script>

<template>
  <section class="space-y-4" aria-labelledby="queries-heading">
    <div class="flex flex-wrap items-center justify-between gap-2">
      <h2 id="queries-heading">Queries</h2>
      <button
        v-if="statistics && !auth.isViewer"
        type="button"
        class="button"
        :aria-disabled="toggle.busy.value"
        @click="toggle.run(!statistics.enabled)"
      >
        {{ statistics.enabled ? "Stop counting" : "Count queries" }}
      </button>
    </div>
    <AlertBox v-if="toggle.error.value">{{ toggle.error.value }}</AlertBox>
    <AlertBox v-if="statistics?.error">{{ statistics.error }}</AlertBox>
    <p v-if="statistics && !statistics.enabled" class="panel hint">
      BIND does not count queries yet. Once it does, you see here how many it
      answers, and for which zones. The counts stay on this server, where all
      its users can read them.
    </p>

    <div v-if="counts" class="grid gap-4 sm:grid-cols-3">
      <StatBox label="Queries answered" :value="counts.queries">
        since BIND started, {{ dateTime(counts.since) }}
      </StatBox>
      <StatBox label="In the last 24 hours" :value="lastDay">
        as far as bindhole has seen them
      </StatBox>
      <StatBox label="Names not found" :value="`${notFound.share}%`">
        {{ notFound.missing }} answers said NXDOMAIN
      </StatBox>
    </div>

    <QueryChart v-if="statistics?.enabled" :points="statistics.history" />

    <div v-if="counts" class="grid items-start gap-4 md:grid-cols-2">
      <div class="panel overflow-x-auto p-0">
        <table class="table">
          <thead>
            <tr>
              <th>Busiest zones</th>
              <th>Queries</th>
              <th>Not found</th>
            </tr>
          </thead>
          <tbody>
            <tr v-for="[name, zone] in busiest" :key="name">
              <td>
                <RouterLink
                  :to="{ name: 'zone', params: { zone: name } }"
                  class="name"
                >
                  {{ name }}
                </RouterLink>
              </td>
              <td>{{ zone.queries }}</td>
              <td>{{ zone.nxdomain }}</td>
            </tr>
            <tr v-if="busiest.length === 0">
              <td colspan="3" class="text-muted">BIND counts no zone.</td>
            </tr>
          </tbody>
        </table>
      </div>
      <div class="panel grid grid-cols-2 gap-4 p-0">
        <table class="table self-start">
          <thead>
            <tr>
              <th>Record type</th>
              <th>Queries</th>
            </tr>
          </thead>
          <tbody>
            <tr v-for="[type, n] in largestFirst(counts.types)" :key="type">
              <td class="name">{{ type }}</td>
              <td>{{ n }}</td>
            </tr>
          </tbody>
        </table>
        <table class="table self-start">
          <thead>
            <tr>
              <th>Answer</th>
              <th>Count</th>
            </tr>
          </thead>
          <tbody>
            <tr v-for="[code, n] in largestFirst(counts.responses)" :key="code">
              <td class="name">{{ code }}</td>
              <td>{{ n }}</td>
            </tr>
          </tbody>
        </table>
      </div>
    </div>
  </section>
</template>
