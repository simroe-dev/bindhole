<script setup lang="ts">
import { onMounted, reactive, ref, watch } from "vue";

import { api } from "../api";
import type { ZoneDefaults } from "../api/types";
import { mailFromName, nameFromMail } from "../lib/names";
import { defaultTtlHint, soaTimes, timeHint } from "../lib/soa";
import { useLoad, useTask } from "../lib/task";
import { useAuthStore } from "../stores/auth";
import { useNoticesStore } from "../stores/notices";
import AlertBox from "./AlertBox.vue";
import FormField from "./FormField.vue";
import LoadError from "./LoadError.vue";

const auth = useAuthStore();
const notices = useNoticesStore();
const times = [
  { key: "default_ttl", label: "Default TTL", hint: defaultTtlHint },
  ...soaTimes,
] as const;

const { data, error, load } = useLoad(api.getZoneDefaults);
onMounted(load);

const servers = ref(""); // one on each line
const mail = ref("");
const seconds = reactive({
  default_ttl: 0,
  refresh: 0,
  retry: 0,
  expire: 0,
  minimum: 0,
});
watch(data, (saved) => {
  if (!saved) return;
  servers.value = saved.name_servers.join("\n");
  mail.value = mailFromName(saved.rname);
  for (const { key } of times) seconds[key] = saved[key];
});

function edited(): ZoneDefaults {
  const lines = servers.value.split("\n").map((line) => line.trim());
  const address = mail.value.trim();
  return {
    name_servers: lines.filter((line) => line !== ""),
    rname: address && nameFromMail(address),
    ...seconds,
  };
}

const {
  busy,
  error: saveError,
  run,
} = useTask(async () => {
  data.value = await api.setZoneDefaults(edited());
  notices.add("The defaults for new zones are saved.");
});
</script>

<template>
  <section class="panel space-y-4">
    <h2>New zones</h2>
    <LoadError :error="error" @retry="load()" />
    <p v-if="!data && !error" class="text-muted">Loading…</p>
    <form
      v-if="data"
      class="space-y-5"
      :inert="auth.isViewer"
      @submit.prevent="run()"
    >
      <p class="hint">
        A new zone gets these where its form or request says nothing. The zones
        that there are keep theirs.
      </p>
      <FormField
        v-slot="field"
        label="Name servers"
        hint="One full name on each line, with a dot at the end, like ns1.example.com."
      >
        <textarea
          v-bind="field"
          v-model="servers"
          class="input name"
          rows="2"
          autocapitalize="none"
          spellcheck="false"
        ></textarea>
      </FormField>
      <FormField
        v-slot="field"
        label="Mail address of the admin of new zones"
        hint="If this is empty: hostmaster at each zone."
      >
        <input
          v-bind="field"
          v-model="mail"
          class="input name"
          autocomplete="off"
          autocapitalize="none"
          spellcheck="false"
        />
      </FormField>
      <p class="hint">All times are in seconds.</p>
      <div class="grid gap-4 sm:grid-cols-2">
        <FormField
          v-for="time in times"
          :key="time.key"
          v-slot="field"
          :label="time.label"
          :hint="timeHint(seconds[time.key], time.hint)"
        >
          <input
            v-bind="field"
            v-model="seconds[time.key]"
            type="number"
            min="0"
            max="2147483647"
            class="input"
            required
          />
        </FormField>
      </div>
      <AlertBox v-if="saveError">{{ saveError }}</AlertBox>
      <button
        v-if="!auth.isViewer"
        class="button button-primary"
        :aria-disabled="busy"
      >
        Save defaults
      </button>
    </form>
  </section>
</template>
