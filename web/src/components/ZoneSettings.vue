<script setup lang="ts">
import type { Zone } from "../api/types";
import { mailFromName } from "../lib/names";
import { duration } from "../lib/time";

defineProps<{ settings: Zone; canEdit: boolean }>();
defineEmits<{ change: [] }>();
</script>

<template>
  <section class="panel">
    <div class="mb-4 flex items-center justify-between gap-2">
      <h2>Settings</h2>
      <button
        v-if="canEdit"
        type="button"
        class="button"
        @click="$emit('change')"
      >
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
</template>
