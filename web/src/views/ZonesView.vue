<script setup lang="ts">
import { computed, onMounted, ref } from "vue";
import { useRouter } from "vue-router";
import { api, type ZoneApi } from "../api";
import type { NewZone } from "../api/types";
import LoadError from "../components/LoadError.vue";
import NewZoneDialog from "../components/NewZoneDialog.vue";
import { addressOf } from "../lib/names";
import { useLoad } from "../lib/task";
import { useAuthStore } from "../stores/auth";
import { useNoticesStore } from "../stores/notices";
import { useZonesStore } from "../stores/zones";

const router = useRouter();
const store = useZonesStore();
const notices = useNoticesStore();
const auth = useAuthStore();

const {
  data: deleted,
  error: deletedError,
  load: loadDeleted,
} = useLoad(api.listDeletedZones);

// Only for a column, so a failure here needs no message.
const { data: statistics, load: loadStatistics } = useLoad(() =>
  api.getStatistics(),
);
const counts = computed(() => statistics.value?.zones);

async function load(): Promise<void> {
  void loadStatistics();
  await Promise.all([store.load(), loadDeleted()]);
}
onMounted(load);

const creating = ref(false);
const search = ref("");
const rows = computed(() =>
  store.zones?.map((zone) => ({ zone, network: addressOf(zone.name) ?? "" })),
);
const found = computed(() => {
  const text = search.value.trim().toLowerCase();
  return rows.value?.filter(
    ({ zone, network }) => zone.name.includes(text) || network.includes(text),
  );
});

async function create(input: NewZone, via: ZoneApi): Promise<void> {
  const zone = await store.create(input, via);
  notices.add(`The zone ${zone.name} is ready.`);
  await router.push({ name: "zone", params: { zone: zone.name } });
}
</script>

<template>
  <div class="mb-6 flex flex-wrap items-center justify-between gap-2">
    <h1>Zones</h1>
    <button
      v-if="!auth.isViewer"
      type="button"
      class="button button-primary"
      @click="creating = true"
    >
      New zone
    </button>
  </div>
  <LoadError
    :error="store.error || deletedError"
    class="mb-6"
    @retry="load()"
  />

  <div v-if="rows?.length === 0" class="panel">
    <p>There are no zones yet.</p>
    <p class="hint mt-1">
      bindhole lists the files in its zone directory that have a name like
      example.com.zone.
    </p>
  </div>
  <div v-else-if="rows" class="panel p-0">
    <div class="border-b border-line p-3">
      <input
        v-model="search"
        type="search"
        class="input sm:max-w-xs"
        placeholder="Search"
        aria-label="Search for a zone"
      />
    </div>
    <div class="overflow-x-auto">
      <table class="table">
        <thead>
          <tr>
            <th>Zone</th>
            <th>Records</th>
            <th>Serial</th>
            <th v-if="counts">Queries</th>
          </tr>
        </thead>
        <tbody>
          <tr v-for="{ zone, network } in found" :key="zone.name">
            <td>
              <div class="flex flex-wrap items-baseline gap-x-2">
                <RouterLink
                  v-if="zone.error === undefined"
                  :to="{ name: 'zone', params: { zone: zone.name } }"
                  class="name"
                >
                  {{ zone.name }}
                </RouterLink>
                <span v-else class="name">{{ zone.name }}</span>
                <span v-if="network" class="hint">{{ network }}</span>
              </div>
            </td>
            <template v-if="zone.error === undefined">
              <td>{{ zone.records }}</td>
              <td>{{ zone.serial }}</td>
              <td v-if="counts">{{ counts[zone.name]?.queries ?? "–" }}</td>
            </template>
            <td
              v-else
              :colspan="counts ? 3 : 2"
              class="wrap-anywhere text-warn"
            >
              {{ zone.error }}
              <RouterLink
                :to="{ name: 'history', params: { zone: zone.name } }"
              >
                Restore an earlier version
              </RouterLink>
            </td>
          </tr>
          <tr v-if="found?.length === 0">
            <td :colspan="counts ? 4 : 3" class="text-muted">
              No zone has this in its name.
            </td>
          </tr>
        </tbody>
      </table>
    </div>
  </div>
  <p v-else-if="!store.error" class="text-muted">Loading…</p>

  <section v-if="deleted?.length" class="panel mt-6">
    <h2>Deleted zones</h2>
    <p class="hint mb-2">bindhole can bring them back from its backups.</p>
    <ul class="space-y-1">
      <li v-for="name in deleted" :key="name">
        <RouterLink
          :to="{ name: 'history', params: { zone: name } }"
          class="name"
        >
          {{ name }}
        </RouterLink>
      </li>
    </ul>
  </section>

  <NewZoneDialog v-if="creating" :create="create" @close="creating = false" />
</template>
