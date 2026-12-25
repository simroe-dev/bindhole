<script setup lang="ts">
import { computed } from "vue";
import type { DnsRecord } from "../api/types";
import { isChangeable } from "../lib/records";
import RecordName from "./RecordName.vue";

const props = defineProps<{
  record: DnsRecord;
  data: string; // as a zone file shows it
  address: string; // that the name of a reverse zone stands for, or ""
  canEdit: boolean;
  changed: boolean; // stands out
  selected: boolean;
  explained: boolean; // its problem is written out
}>();
defineEmits<{
  select: [];
  explain: [];
  edit: [];
  remove: [];
  lock: [];
}>();

const changeable = computed(() => isChangeable(props.record));
const lockVerb = computed(() => (props.record.lock ? "Unlock" : "Lock"));
const lockLabel = computed(
  () => `${lockVerb.value} ${props.record.name} ${props.record.type}`,
);
</script>

<template>
  <tr :class="{ 'bg-raised': changed }">
    <td v-if="canEdit" class="w-0">
      <input
        v-if="changeable"
        type="checkbox"
        class="scroll-mb-32"
        :aria-label="`Select ${record.name} ${record.type} ${data}`"
        :checked="selected"
        @change="$emit('select')"
      />
    </td>
    <RecordName
      :record="record"
      :address="address"
      :explained="explained"
      @explain="$emit('explain')"
    />
    <td>{{ record.type }}</td>
    <td class="name min-w-48">
      <span class="line-clamp-3" :title="data">{{ data }}</span>
    </td>
    <td class="whitespace-nowrap">
      <template v-if="record.ttl !== null">{{ record.ttl }}</template>
      <span v-else class="text-muted">default</span>
    </td>
    <td v-if="canEdit" class="text-right whitespace-nowrap">
      <span v-if="record.read_only" class="text-muted"> read-only </span>
      <template v-if="changeable">
        <button
          type="button"
          class="button px-2 py-0.5"
          :aria-label="`Change ${record.name} ${record.type}`"
          @click="$emit('edit')"
        >
          Change
        </button>
        <button
          type="button"
          class="button ml-1 px-2 py-0.5 text-bad"
          :aria-label="`Delete ${record.name} ${record.type}`"
          @click="$emit('remove')"
        >
          Delete
        </button>
      </template>
      <button
        v-if="record.lock || !record.read_only"
        type="button"
        class="button ml-1 px-2 py-0.5"
        :aria-label="lockLabel"
        @click="$emit('lock')"
      >
        {{ lockVerb }}
      </button>
    </td>
  </tr>
</template>
