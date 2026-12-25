<script setup lang="ts">
import type { DnsRecord } from "../api/types";

// The name of a record, with what is wrong with it and what locks it.
defineProps<{
  record: DnsRecord;
  address: string; // that the name of a reverse zone stands for, or ""
  explained: boolean; // its problem is written out, as a tooltip needs a pointer
}>();
defineEmits<{ explain: [] }>();
</script>

<template>
  <td class="name min-w-32 sm:min-w-44">
    {{ record.name }}
    <button
      v-if="record.problem"
      type="button"
      class="cursor-help align-text-bottom text-bad"
      :title="record.problem"
      :aria-label="`Problem with ${record.name} ${record.type}: ${record.problem}`"
      :aria-expanded="explained"
      @click="$emit('explain')"
    >
      <svg
        viewBox="0 0 16 16"
        class="size-4"
        fill="currentColor"
        aria-hidden="true"
      >
        <path
          fill-rule="evenodd"
          d="M8 1 15.5 14.5H.5ZM7.25 6v4h1.5V6Zm0 5.25v1.5h1.5v-1.5Z"
        />
      </svg>
    </button>
    <span v-if="record.problem && explained" class="block font-sans text-bad">
      {{ record.problem }}
    </span>
    <span v-if="address" class="hint block font-sans">
      {{ address }}
    </span>
    <span v-if="record.lock" class="hint block font-sans">
      Locked{{ record.lock.comment ? `: ${record.lock.comment}` : "" }}
    </span>
  </td>
</template>
