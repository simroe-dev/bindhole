<script setup lang="ts">
import { ref } from "vue";
import { api, type ZoneApi } from "../api";
import type { Conflict } from "../api/types";
import { conflictTitle, conflictValue } from "../lib/cluster";
import { useTask } from "../lib/task";
import { dateTime } from "../lib/time";
import { useBindStore } from "../stores/bind";
import { useNoticesStore } from "../stores/notices";
import AlertBox from "./AlertBox.vue";
import AppDialog from "./AppDialog.vue";

// Where two servers changed the same, the lost change can be taken instead.
defineProps<{ conflicts: Conflict[]; canEdit: boolean }>();
const emit = defineEmits<{ changed: [] }>();

const notices = useNoticesStore();
const bind = useBindStore();
const using = ref<Conflict>(); // the dialog asks about it

// These change a zone or BIND, which needs an apply before others get it.
const appliedLater: Conflict["kind"][] = [
  "records",
  "settings",
  "replaced",
  "zone",
  "option",
];

const { busy, error, run } = useTask(async (c: Conflict) => {
  await api.dismissConflict(c.id);
  emit("changed");
});

function use(c: Conflict) {
  return async (zones: ZoneApi): Promise<void> => {
    await zones.useConflict(c.id);
    notices.add("Done.");
    await bind.load();
    emit("changed");
  };
}
</script>

<template>
  <section class="panel space-y-3">
    <h2>Conflicting changes</h2>
    <p class="hint">
      Where two servers changed the same without knowing of each other, the
      later change is served. The other ones are here.
    </p>
    <AlertBox v-if="error">{{ error }}</AlertBox>
    <ul class="space-y-3">
      <li v-for="c in conflicts" :key="c.id" class="border-t border-line pt-3">
        <p class="font-medium wrap-anywhere">{{ conflictTitle(c) }}</p>
        <p class="text-sm wrap-anywhere">
          Not served: {{ conflictValue(c, c.lost) }} (from {{ c.server }},
          {{ dateTime(c.time) }})
        </p>
        <p class="text-sm wrap-anywhere">
          Served: {{ conflictValue(c, c.served) }}
        </p>
        <div v-if="canEdit" class="mt-2 flex flex-wrap gap-2">
          <button
            v-if="c.usable"
            type="button"
            class="button"
            :aria-label="`Use this one instead: ${conflictTitle(c)}`"
            @click="using = c"
          >
            Use this one instead
          </button>
          <button
            type="button"
            class="button"
            :aria-disabled="busy"
            :aria-label="`Dismiss: ${conflictTitle(c)}`"
            @click="run(c)"
          >
            Dismiss
          </button>
        </div>
      </li>
    </ul>
    <AppDialog
      v-if="using"
      title="Use this one instead?"
      button="Use it"
      :action="use(using)"
      @close="using = undefined"
    >
      <p class="text-sm font-medium wrap-anywhere">
        {{ conflictTitle(using) }}
      </p>
      <p class="text-sm">It takes the place of what is served now.</p>
      <p v-if="using.kind === 'password'" class="text-sm">
        Everyone has to log in again.
      </p>
      <p v-if="appliedLater.includes(using.kind)" class="text-sm">
        Like every change, the others get it once you apply it.
      </p>
    </AppDialog>
  </section>
</template>
