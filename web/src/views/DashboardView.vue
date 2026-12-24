<script setup lang="ts">
import { computed, onMounted, onUnmounted } from "vue";
import AlertBox from "../components/AlertBox.vue";
import LoadError from "../components/LoadError.vue";
import StatBox from "../components/StatBox.vue";
import StatisticsSection from "../components/StatisticsSection.vue";
import { api } from "../api";
import { useLoad, useTask } from "../lib/task";
import { dateTime, duration } from "../lib/time";
import { useAuthStore } from "../stores/auth";
import { useBindStore } from "../stores/bind";
import { useNoticesStore } from "../stores/notices";
import { useZonesStore } from "../stores/zones";

const bind = useBindStore();
const zones = useZonesStore();
const notices = useNoticesStore();
const auth = useAuthStore();
const {
  data: statistics,
  error: statisticsError,
  load: loadStatistics,
} = useLoad(api.getStatistics);

// The layout loads BIND's state once per page; this one also refreshes it. That
// must not keep the session of someone alive who has gone away.
const refreshTime = 30_000; // ms
let timer: ReturnType<typeof setInterval>;
onMounted(() => {
  void zones.load();
  void loadStatistics();
  timer = setInterval(() => {
    if (!document.hidden) {
      void bind.load("background");
      void loadStatistics("", "background");
    }
  }, refreshTime);
});
onUnmounted(() => clearInterval(timer));

const named = computed(() => bind.info?.named);
const status = computed(() =>
  named.value?.reachable ? named.value : undefined,
);
const uptime = computed(() => {
  const start = status.value?.boot_time;
  if (!start) return named.value ? "–" : "…";
  const seconds = (Date.now() - new Date(start).getTime()) / 1000;
  return duration(Math.max(seconds, 0), 1);
});

const reload = useTask(async () => {
  await bind.run("reload");
  notices.add("BIND has read its configuration and all zones again.");
});
</script>

<template>
  <h1 class="mb-6">Dashboard</h1>
  <div class="space-y-6">
    <LoadError :error="bind.error" @retry="bind.load()" />
    <LoadError :error="zones.error" @retry="zones.load()" />
    <LoadError :error="statisticsError" @retry="loadStatistics()" />
    <AlertBox v-if="named && !named.reachable">
      bindhole cannot reach BIND: {{ named.error }}
    </AlertBox>
    <AlertBox v-if="status?.last_reload === 'failed'">
      The last reload failed. BIND goes on with the configuration that it had
      before.
    </AlertBox>
    <AlertBox v-if="zones.broken.length > 0" kind="warn">
      bindhole cannot edit {{ zones.broken.map((z) => z.name).join(", ") }}.
      <RouterLink to="/zones" class="text-inherit underline">
        Show the reason
      </RouterLink>
    </AlertBox>

    <div class="grid gap-4 sm:grid-cols-2 lg:grid-cols-4">
      <StatBox
        label="BIND"
        :value="!named ? '…' : named.reachable ? 'Running' : 'Not reachable'"
        :class="
          named && (named.reachable ? 'border-good' : 'border-bad text-bad')
        "
      >
        {{ status?.version }}
      </StatBox>
      <StatBox label="Uptime of BIND" :value="uptime">
        <template v-if="status?.boot_time">
          since {{ dateTime(status.boot_time) }}
        </template>
      </StatBox>
      <StatBox label="Zones" :value="zones.zones?.length ?? '…'">
        <RouterLink to="/zones">Show all zones</RouterLink>
      </StatBox>
      <StatBox label="Records" :value="zones.zones ? zones.records : '…'">
        in all zones
      </StatBox>
    </div>

    <section class="panel space-y-4">
      <div class="flex flex-wrap items-center justify-between gap-2">
        <h2>Configuration of BIND</h2>
        <button
          v-if="!auth.isViewer"
          type="button"
          class="button"
          :aria-disabled="reload.busy.value"
          @click="reload.run()"
        >
          Reload
        </button>
      </div>
      <AlertBox v-if="reload.error.value">{{ reload.error.value }}</AlertBox>
      <dl
        v-if="status"
        class="grid gap-x-6 gap-y-2 text-sm sm:grid-cols-[auto_1fr]"
      >
        <dt class="text-muted">File</dt>
        <dd class="name">{{ status.config_file }}</dd>
        <template v-if="status.last_configured">
          <dt class="text-muted">Last read</dt>
          <dd>{{ dateTime(status.last_configured) }}</dd>
        </template>
        <dt class="text-muted">Last reload</dt>
        <dd>{{ status.last_reload }}</dd>
        <dt class="text-muted">Query log</dt>
        <dd>
          {{ status.query_logging ? "on" : "off" }},
          <RouterLink to="/queries">see the queries</RouterLink>
        </dd>
        <dt class="text-muted">Zones in use</dt>
        <dd>
          {{ status.zones - status.automatic_zones }}, and
          {{ status.automatic_zones }} that BIND has by itself
        </dd>
      </dl>
    </section>

    <StatisticsSection :statistics="statistics" :reload="loadStatistics" />
  </div>
</template>
