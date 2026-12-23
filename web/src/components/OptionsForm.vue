<script setup lang="ts">
import { computed, ref, watch } from "vue";
import type { NamedOptions } from "../api/types";
import { useTask } from "../lib/task";
import { useConfigStore } from "../stores/config";
import { useNoticesStore } from "../stores/notices";
import AddressList from "./AddressList.vue";
import AlertBox from "./AlertBox.vue";
import FormField from "./FormField.vue";
import ListenInput from "./ListenInput.vue";
import LoadError from "./LoadError.vue";
import RateLimitInput from "./RateLimitInput.vue";
import VersionInput from "./VersionInput.vue";

const labels: Record<keyof NamedOptions, string> = {
  "listen-on": "Take queries on these IPv4 addresses",
  "listen-on-v6": "Take queries on these IPv6 addresses",
  "allow-query": "Answer queries from",
  "allow-transfer": "Give copies of whole zones to",
  recursion: "Look up names of other zones for clients",
  version: "Answer to a question for the version",
  "rate-limit": "Same answers per second to one network",
};
const names = Object.keys(labels) as (keyof NamedOptions)[];

const store = useConfigStore();
const notices = useNoticesStore();

// The form edits a copy. null is an unset option, for which BIND has a default.
const saved = computed<NamedOptions>(() => ({
  "listen-on": null,
  "listen-on-v6": null,
  "allow-query": null,
  "allow-transfer": null,
  recursion: null,
  version: null,
  "rate-limit": null,
  ...store.config?.options,
}));
const draft = ref({ ...saved.value });
const round = ref(0); // the inputs start again when there are new options
watch(saved, () => {
  draft.value = { ...saved.value };
  round.value++;
});

const changes = computed(() =>
  names.filter(
    (name) =>
      JSON.stringify(draft.value[name]) !== JSON.stringify(saved.value[name]),
  ),
);

const { busy, error, run } = useTask(async () => {
  if (changes.value.length === 0) return;
  await store.save(
    Object.fromEntries(changes.value.map((name) => [name, draft.value[name]])),
  );
  notices.add("The options are saved.");
});
</script>

<template>
  <section class="panel space-y-4">
    <h2>Options of BIND</h2>
    <LoadError :error="store.error" @retry="store.load()" />
    <p v-if="!store.config && !store.error" class="text-muted">Loading…</p>
    <form
      v-if="store.config"
      :key="round"
      class="space-y-5"
      @submit.prevent="run()"
    >
      <p class="hint">
        They are in <span class="name">{{ store.config.file }}</span>. Write one
        entry on each line of a list: an address, a network like 192.0.2.0/24,
        the name of an acl, or one of the words any, none, localhost and
        localnets. A ! in front means “not”. The first entry that fits decides.
      </p>
      <AlertBox v-if="store.config.warnings.length > 0" kind="warn">
        <p v-for="warning in store.config.warnings" :key="warning">
          {{ warning }}
        </p>
      </AlertBox>

      <template v-for="name in names" :key="name">
        <div v-if="store.config.read_only[name] !== undefined">
          <p class="label">{{ labels[name] }}</p>
          <p class="name">{{ store.config.read_only[name] }}</p>
          <p class="hint mt-1">
            bindhole cannot edit {{ name }} in the way it is written. Change it
            by hand.
          </p>
        </div>
        <ListenInput
          v-else-if="name === 'listen-on' || name === 'listen-on-v6'"
          v-model="draft[name]"
          :label="labels[name]"
          :hint="`${name}. If this is empty: all addresses.`"
        />
        <FormField
          v-else-if="name === 'allow-query' || name === 'allow-transfer'"
          v-slot="field"
          :label="labels[name]"
          :hint="
            name === 'allow-query'
              ? 'allow-query. If this is empty: everyone.'
              : 'allow-transfer. If this is empty: everyone in BIND 9.18, nobody in BIND 9.20.'
          "
        >
          <AddressList v-bind="field" v-model="draft[name]" />
        </FormField>
        <FormField
          v-else-if="name === 'recursion'"
          v-slot="field"
          :label="labels[name]"
          hint="recursion. A server that is only there for its own zones does not need it."
        >
          <select v-bind="field" v-model="draft[name]" class="input">
            <option :value="null">
              Not set: yes, for the networks of this server
            </option>
            <option :value="true">Yes</option>
            <option :value="false">No</option>
          </select>
        </FormField>
        <RateLimitInput
          v-else-if="name === 'rate-limit'"
          v-model="draft[name]"
          :label="labels[name]"
          hint="rate-limit. Against floods that use this server to attack others. Empty: no limit, and the whole statement is removed."
        />
        <VersionInput
          v-else
          v-model="draft[name]"
          :label="labels[name]"
          hint="version"
        />
      </template>

      <AlertBox v-if="error">{{ error }}</AlertBox>
      <button
        class="button button-primary"
        :aria-disabled="busy || changes.length === 0"
      >
        Save options
      </button>
    </form>
  </section>
</template>
