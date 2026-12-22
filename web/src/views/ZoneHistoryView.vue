<script setup lang="ts">
import { computed, onMounted, ref } from "vue";
import { useRouter } from "vue-router";
import { api } from "../api";
import type { DnsRecord, ZoneVersion } from "../api/types";
import AppDialog from "../components/AppDialog.vue";
import LoadError from "../components/LoadError.vue";
import { formatData } from "../lib/records";
import { useLoad } from "../lib/task";
import { dateTime } from "../lib/time";
import { useNoticesStore } from "../stores/notices";
import { useZonesStore } from "../stores/zones";

const props = defineProps<{ zone: string }>();
const router = useRouter();
const zones = useZonesStore();
const notices = useNoticesStore();

const {
  data: zoneHistory,
  error,
  load,
} = useLoad(() => api.getHistory(props.zone));
onMounted(load);

interface Line {
  key: string;
  kind: "Added" | "Removed";
  text: string;
}

const most = 10; // of the records of one change that are listed

function line(kind: Line["kind"], record: DnsRecord): Line {
  const ttl = record.ttl === null ? "" : ` (TTL ${record.ttl})`;
  const text = `${record.name} ${record.type} ${formatData(record)}${ttl}`;
  return { key: kind + record.id, kind, text };
}

const changes = computed(() =>
  (zoneHistory.value?.versions ?? []).map((version, i) => {
    const lines = [
      ...version.added.map((record) => line("Added", record)),
      ...version.removed.map((record) => line("Removed", record)),
    ];
    // The newest change of a deleted zone is its deletion.
    const deletion = zoneHistory.value?.deleted && i === 0;
    return {
      version,
      title: `${deletion ? "Deleted" : "Changed"} ${dateTime(version.replaced)}`,
      lines: lines.slice(0, most),
      more: Math.max(0, lines.length - most),
    };
  }),
);

const restoring = ref<ZoneVersion>();

async function restore(): Promise<void> {
  const version = restoring.value;
  if (!version) {
    return;
  }
  await zones.restore(props.zone, version.id);
  notices.add(`The zone ${props.zone} is restored.`);
  await router.push({ name: "zone", params: { zone: props.zone } });
}
</script>

<template>
  <div class="mb-6">
    <p class="text-sm">
      <RouterLink v-if="zoneHistory?.deleted" to="/zones">Zones</RouterLink>
      <RouterLink v-else :to="{ name: 'zone', params: { zone } }">
        {{ zone }}
      </RouterLink>
    </p>
    <h1>History of {{ zone }}</h1>
    <p v-if="zoneHistory?.deleted" class="hint">
      This zone is deleted. Restore a version to bring it back.
    </p>
  </div>

  <LoadError :error="error" class="mb-6" @retry="load()" />
  <p v-if="zoneHistory?.versions.length === 0" class="panel">
    bindhole has no earlier version of this zone.
  </p>
  <ol v-else-if="zoneHistory" class="space-y-4">
    <li v-for="change in changes" :key="change.version.id" class="panel">
      <div class="flex items-center justify-between gap-2">
        <h2>{{ change.title }}</h2>
        <button
          type="button"
          class="button"
          :aria-label="`Restore the version with serial ${change.version.serial}`"
          @click="restoring = change.version"
        >
          Restore
        </button>
      </div>
      <p class="hint mb-2">
        Before this change the zone had serial {{ change.version.serial }}.
      </p>
      <ul class="text-sm">
        <li
          v-for="{ key, kind, text } in change.lines"
          :key="key"
          class="name"
          :class="kind === 'Added' ? 'text-good' : 'text-bad'"
        >
          {{ kind }} {{ text }}
        </li>
        <li v-if="change.more > 0">and {{ change.more }} more</li>
        <li v-if="change.version.settings">
          The settings of the zone changed.
        </li>
        <li v-else-if="change.lines.length === 0">No record changed.</li>
      </ul>
    </li>
  </ol>
  <p v-else-if="!error" class="text-muted">Loading…</p>

  <AppDialog
    v-if="restoring"
    :title="`Restore the zone ${zone}?`"
    button="Restore"
    :action="restore"
    @close="restoring = undefined"
  >
    <p class="text-sm">
      It becomes what it was before the change of
      {{ dateTime(restoring.replaced) }}, with a new serial.
      <template v-if="!zoneHistory?.deleted">
        What it is now stays in the history.
      </template>
    </p>
  </AppDialog>
</template>
