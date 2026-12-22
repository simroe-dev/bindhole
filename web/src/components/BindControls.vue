<script setup lang="ts">
import { ref } from "vue";
import type { BindCommand } from "../api/types";
import { useTask } from "../lib/task";
import { useBindStore } from "../stores/bind";
import { useNoticesStore } from "../stores/notices";
import AlertBox from "./AlertBox.vue";
import AppDialog from "./AppDialog.vue";

const bind = useBindStore();
const notices = useNoticesStore();

const confirming = ref(false);
const { busy, error, run } = useTask(async (command: BindCommand) => {
  await bind.run(command);
  notices.add(
    command === "reload"
      ? "BIND has read its configuration and all zones again."
      : "BIND has read its configuration again.",
  );
});

async function restart(): Promise<void> {
  await bind.run("restart");
  notices.add("BIND has restarted.");
}
</script>

<template>
  <section class="panel space-y-4">
    <h2>Control BIND</h2>
    <AlertBox v-if="error">{{ error }}</AlertBox>
    <dl
      class="grid items-center gap-x-4 gap-y-3 text-sm sm:grid-cols-[8rem_1fr]"
    >
      <dt>
        <button
          type="button"
          class="button w-full"
          :aria-disabled="busy"
          @click="run('reload')"
        >
          Reload
        </button>
      </dt>
      <dd>Read the configuration and all zones again.</dd>
      <dt>
        <button
          type="button"
          class="button w-full"
          :aria-disabled="busy"
          @click="run('reconfig')"
        >
          Reconfigure
        </button>
      </dt>
      <dd>
        Read the configuration again, but only the zones that are new. This is
        faster if there are many.
      </dd>
      <dt>
        <button type="button" class="button w-full" @click="confirming = true">
          Restart
        </button>
      </dt>
      <dd>
        Stop BIND and start it again. Nothing that you change here needs this.
      </dd>
    </dl>
  </section>

  <AppDialog
    v-if="confirming"
    title="Restart BIND?"
    button="Restart"
    danger
    :action="restart"
    @close="confirming = false"
  >
    <p class="text-sm">For a moment, nobody gets an answer from this server.</p>
  </AppDialog>
</template>
