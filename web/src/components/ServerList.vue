<script setup lang="ts">
import { ref } from "vue";
import { api } from "../api";
import type { Member } from "../api/types";
import { dateTime } from "../lib/time";
import AppDialog from "./AppDialog.vue";

defineProps<{ members: Member[]; canEdit: boolean }>();
const emit = defineEmits<{ changed: [] }>();

const removing = ref<Member>(); // the dialog asks about it

/** Returns what the dialog does to remove member. */
function removal(member: Member) {
  return async (): Promise<void> => {
    await api.removeServer(member.id);
    emit("changed");
  };
}

function state(member: Member): string {
  if (member.self) return "This server";
  if (member.problem) return member.problem;
  if (member.last_contact) {
    return `Last contact: ${dateTime(member.last_contact)}`;
  }
  return "Not reached yet";
}
</script>

<template>
  <section class="panel space-y-3">
    <h2>Servers of the cluster</h2>
    <ul class="space-y-3">
      <li
        v-for="member in members"
        :key="member.id"
        class="flex flex-wrap items-center gap-x-4 gap-y-1 border-t border-line pt-3"
      >
        <span class="font-medium">{{ member.name }}</span>
        <span class="text-sm text-muted wrap-anywhere">{{ member.url }}</span>
        <span
          class="text-sm wrap-anywhere"
          :class="member.problem ? 'text-bad' : 'text-muted'"
        >
          {{ state(member) }}
        </span>
        <button
          v-if="canEdit && !member.self"
          type="button"
          class="button ml-auto"
          :aria-label="`Remove ${member.name}`"
          @click="removing = member"
        >
          Remove
        </button>
      </li>
    </ul>
    <AppDialog
      v-if="removing"
      :title="`Remove ${removing.name} from the cluster?`"
      button="Remove"
      danger
      :action="removal(removing)"
      @close="removing = undefined"
    >
      <p class="text-sm">
        It keeps what it has. If you no longer trust it, change the web
        passwords.
      </p>
    </AppDialog>
  </section>
</template>
