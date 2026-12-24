<script setup lang="ts">
import { ref } from "vue";
import { api } from "../api";
import { useTask } from "../lib/task";
import { dateTime } from "../lib/time";
import AlertBox from "./AlertBox.vue";

const invite = ref<{ join: string; expires: string }>();
const { busy, error, run } = useTask(async () => {
  invite.value = await api.inviteServer();
});
const { error: copyError, run: copy } = useTask(async (text: string) => {
  await navigator.clipboard.writeText(text);
});
</script>

<template>
  <section class="panel space-y-3">
    <h2>Add a server</h2>
    <p class="hint">
      The new server needs bindhole with TLS, and the two have to reach each
      other's web UI.
    </p>
    <button
      type="button"
      class="button button-primary"
      :aria-disabled="busy"
      @click="run()"
    >
      Add a server
    </button>
    <AlertBox v-if="error">{{ error }}</AlertBox>
    <template v-if="invite">
      <p class="text-sm">
        On the new server, run
        <code class="name">sudo bindhole cluster join</code> and paste this. It
        works once, until {{ dateTime(invite.expires) }}.
      </p>
      <textarea
        :value="invite.join"
        aria-label="Join string"
        class="input name w-full"
        rows="4"
        readonly
      ></textarea>
      <AlertBox v-if="copyError">{{ copyError }}</AlertBox>
      <button type="button" class="button" @click="copy(invite.join)">
        Copy
      </button>
    </template>
  </section>
</template>
