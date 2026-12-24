<script setup lang="ts">
import { computed, ref, watch } from "vue";
import type { NamedOptions } from "../api/types";
import { useTask } from "../lib/task";
import { useAuthStore } from "../stores/auth";
import { useConfigStore } from "../stores/config";
import { useNoticesStore } from "../stores/notices";
import AddressList from "./AddressList.vue";
import AlertBox from "./AlertBox.vue";
import AnswerInput from "./AnswerInput.vue";
import FormField from "./FormField.vue";
import ListenInput from "./ListenInput.vue";
import LoadError from "./LoadError.vue";
import RateLimitInput from "./RateLimitInput.vue";

const labels: Record<keyof NamedOptions, string> = {
  "listen-on": "Take queries on these IPv4 addresses",
  "listen-on-v6": "Take queries on these IPv6 addresses",
  "allow-query": "Answer queries from",
  "allow-transfer": "Give copies of whole zones to",
  recursion: "Look up names of other zones for clients",
  "allow-recursion": "Look up names of other zones only for",
  version: "Answer to a question for the version",
  hostname: "Answer to a question for the host name",
  "server-id": "Answer to id.server and NSID",
  "rate-limit": "Same answers per second to one network",
};
const names = Object.keys(labels) as (keyof NamedOptions)[];

// What named says about itself, see AnswerInput.
const answers = {
  version: {
    words: { none: "No answer" },
    unset: "Not set: the real version",
    hint: "version. Its number helps attackers to find its flaws.",
  },
  hostname: {
    words: { none: "No answer" },
    unset: "Not set: the real host name",
    hint: "hostname. The name of the machine that BIND runs on.",
  },
  "server-id": {
    words: { none: "No answer", hostname: "The host name" },
    unset: "Not set: no answer",
    hint: "server-id. Some use it to tell anycast servers apart.",
  },
};

const store = useConfigStore();
const notices = useNoticesStore();
const auth = useAuthStore();

// The form edits a copy. null is an unset option, for which BIND has a default.
const saved = computed<NamedOptions>(() => ({
  "listen-on": null,
  "listen-on-v6": null,
  "allow-query": null,
  "allow-transfer": null,
  recursion: null,
  "allow-recursion": null,
  version: null,
  hostname: null,
  "server-id": null,
  "rate-limit": null,
  ...store.config?.options,
}));
const draft = ref({ ...saved.value });
const round = ref(0); // the inputs start again when there are new options
watch(saved, () => {
  draft.value = { ...saved.value };
  round.value++;
});

// Saving null for one of these closes it, so BIND's default is no choice.
function isClosed(name: keyof NamedOptions): boolean {
  return store.config?.closed_by_default.includes(name) ?? false;
}

function answerUnset(name: keyof typeof answers): string | undefined {
  // Unset in named.conf, it answers as BIND does until it is saved.
  const offered = !isClosed(name) || saved.value[name] === null;
  return offered ? answers[name].unset : undefined;
}

function addressHint(
  name: "allow-query" | "allow-transfer" | "allow-recursion",
): string {
  if (name === "allow-query") {
    return "allow-query. If this is empty: everyone.";
  }
  if (name === "allow-recursion") {
    return "allow-recursion. If this is empty: the networks of this server, or if “Answer queries from” is set, those in it. Never let everyone in: attackers use such servers to flood others.";
  }
  if (isClosed(name)) {
    return "allow-transfer. Who may copy whole zones, such as your secondary name servers. Default: nobody.";
  }
  return "allow-transfer. If this is empty: everyone in BIND 9.18, nobody in BIND 9.20.";
}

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
      :inert="auth.isViewer"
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
          v-else-if="
            name === 'allow-query' ||
            name === 'allow-transfer' ||
            name === 'allow-recursion'
          "
          v-slot="field"
          :label="labels[name]"
          :hint="addressHint(name)"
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
            <option :value="null">Not set: yes</option>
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
        <AnswerInput
          v-else
          v-model="draft[name]"
          :label="labels[name]"
          :words="answers[name].words"
          :unset="answerUnset(name)"
          :hint="answers[name].hint"
        />
      </template>

      <AlertBox v-if="error">{{ error }}</AlertBox>
      <button
        v-if="!auth.isViewer"
        class="button button-primary"
        :aria-disabled="busy || changes.length === 0"
      >
        Save options
      </button>
    </form>
  </section>
</template>
