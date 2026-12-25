<script setup lang="ts">
import type { ZoneCounts, ZoneItem } from "../api/types";

// A zone in the list of all zones.
defineProps<{
  zone: ZoneItem;
  network: string; // that a reverse zone stands for, or ""
  counts: Record<string, ZoneCounts> | undefined; // if BIND counts queries
}>();
</script>

<template>
  <tr>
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
    <td v-else :colspan="counts ? 3 : 2" class="wrap-anywhere text-warn">
      {{ zone.error }}
      <RouterLink :to="{ name: 'history', params: { zone: zone.name } }">
        Restore an earlier version
      </RouterLink>
    </td>
  </tr>
</template>
