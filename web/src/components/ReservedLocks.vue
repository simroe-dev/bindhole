<script setup lang="ts">
import type { RecordLock } from "../api/types";

// Locks of names without records, which no row of the table can show.
defineProps<{ locks: RecordLock[]; canEdit: boolean }>();
defineEmits<{ unlock: [lock: RecordLock] }>();
</script>

<template>
  <ul v-if="locks.length > 0" class="border-b border-line p-3 text-sm">
    <li
      v-for="lock in locks"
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
        v-if="canEdit"
        type="button"
        class="button px-2 py-0.5"
        :aria-label="`Unlock ${lock.name} ${lock.type}`"
        @click="$emit('unlock', lock)"
      >
        Unlock
      </button>
    </li>
  </ul>
</template>
