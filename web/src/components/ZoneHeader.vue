<script setup lang="ts">
import { api } from "../api";
import type { ZoneCounts } from "../api/types";
import { addressOf } from "../lib/names";

// The top of the page of a zone: its name, and what can be done with it.
defineProps<{
  zone: string;
  queries: ZoneCounts | undefined; // if BIND counts them
  loaded: boolean; // the settings of the zone are there
  canDelete: boolean;
}>();
defineEmits<{ test: []; remove: [] }>();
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
        v-if="loaded"
        :href="api.zoneFileUrl(zone)"
        class="button text-ink hover:no-underline"
        download
      >
        Export
      </a>
      <button v-if="loaded" type="button" class="button" @click="$emit('test')">
        Test a record
      </button>
      <button
        v-if="loaded && canDelete"
        type="button"
        class="button button-danger"
        @click="$emit('remove')"
      >
        Delete zone
      </button>
    </div>
  </div>
</template>
