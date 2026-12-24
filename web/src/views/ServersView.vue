<script setup lang="ts">
import { computed, onMounted } from "vue";
import { api } from "../api";
import AlertBox from "../components/AlertBox.vue";
import ConflictList from "../components/ConflictList.vue";
import InviteServer from "../components/InviteServer.vue";
import LoadError from "../components/LoadError.vue";
import ServerList from "../components/ServerList.vue";
import { useLoad } from "../lib/task";
import { useAuthStore } from "../stores/auth";

const auth = useAuthStore();
const { data, error, load } = useLoad(api.getCluster);
onMounted(load);

const problems = computed(() => Object.entries(data.value?.problems ?? {}));
</script>

<template>
  <h1 class="mb-6">Servers</h1>
  <LoadError :error="error" @retry="load()" />
  <p v-if="!data && !error" class="text-muted">Loading…</p>
  <div v-if="data" class="space-y-6">
    <AlertBox v-if="data.removed">
      This server has been removed from the cluster. To leave it, run
      <code class="name">sudo bindhole cluster leave</code>.
    </AlertBox>
    <section v-if="!data.cluster" class="panel">
      <p class="text-sm">
        This server works on its own. Other bindhole servers can join it, and
        then all of them share their zones, DNS options and web passwords.
      </p>
    </section>
    <ServerList
      v-else
      :members="data.members"
      :can-edit="!auth.isViewer"
      @changed="load()"
    />
    <section v-if="problems.length > 0" class="panel space-y-2">
      <h2>Not in sync</h2>
      <ul class="text-sm">
        <li
          v-for="[name, reason] in problems"
          :key="name"
          class="wrap-anywhere"
        >
          {{ name }}: {{ reason }}
        </li>
      </ul>
    </section>
    <ConflictList
      v-if="data.conflicts.length > 0"
      :conflicts="data.conflicts"
      :can-edit="!auth.isViewer"
      @changed="load()"
    />
    <InviteServer v-if="!auth.isViewer && !data.removed" />
  </div>
</template>
