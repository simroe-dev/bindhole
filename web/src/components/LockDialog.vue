<script setup lang="ts">
import { ref } from "vue";
import type { RecordLock } from "../api/types";
import AppDialog from "./AppDialog.vue";
import FormField from "./FormField.vue";

// A lock is for all records of a name and type, so a dialog says so before one
// row's button changes others.
const props = defineProps<{
  name: string;
  type: string;
  current: RecordLock | undefined; // if there is one, the dialog removes it
  add: (lock: RecordLock) => Promise<unknown>;
  remove: (lock: RecordLock) => Promise<unknown>;
}>();
defineEmits<{ close: [] }>();

const comment = ref("");

function lock(): Promise<unknown> {
  const why = comment.value.trim();
  return props.add({
    name: props.name,
    type: props.type,
    ...(why && { comment: why }),
  });
}
</script>

<template>
  <AppDialog
    v-if="current"
    :title="`Unlock the ${type} records of ${name}?`"
    button="Unlock"
    :action="() => remove({ name, type })"
    @close="$emit('close')"
  >
    <p class="text-sm">They can then be changed and deleted again.</p>
    <p v-if="current.comment" class="text-sm wrap-anywhere">
      Why they are locked: {{ current.comment }}
    </p>
  </AppDialog>
  <AppDialog
    v-else
    :title="`Lock the ${type} records of ${name}?`"
    button="Lock"
    :action="lock"
    @close="$emit('close')"
  >
    <p class="text-sm">
      Until you unlock them, bindhole refuses every change to them, also by a
      restore, and does not delete the zone.
    </p>
    <FormField
      v-slot="field"
      label="Why (optional)"
      hint="Shown to those whom the lock stops."
    >
      <input
        v-bind="field"
        v-model="comment"
        class="input"
        maxlength="256"
        autocomplete="off"
        autofocus
      />
    </FormField>
  </AppDialog>
</template>
