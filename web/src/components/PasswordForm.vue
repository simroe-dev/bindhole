<script setup lang="ts">
import { ref } from "vue";
import { useRouter } from "vue-router";
import { useTask, UserError } from "../lib/task";
import { useAuthStore } from "../stores/auth";
import { useNoticesStore } from "../stores/notices";
import AlertBox from "./AlertBox.vue";
import FormField from "./FormField.vue";

const router = useRouter();
const auth = useAuthStore();
const notices = useNoticesStore();

const current = ref("");
const password = ref("");
const repeated = ref("");
const { busy, error, run } = useTask(async () => {
  if (password.value !== repeated.value)
    throw new UserError("The two new passwords are not the same.");
  await auth.setPassword(current.value, password.value);
  notices.add("The password is changed. Log in with the new one.");
  await router.push({ name: "login" });
});
</script>

<template>
  <section class="panel">
    <form class="max-w-sm space-y-4" @submit.prevent="run()">
      <h2>Password for this web UI</h2>
      <FormField v-slot="field" label="Current password">
        <input
          v-bind="field"
          v-model="current"
          type="password"
          autocomplete="current-password"
          required
          class="input"
        />
      </FormField>
      <FormField
        v-slot="field"
        label="New password"
        hint="At least 8 characters. All browsers have to log in again."
      >
        <input
          v-bind="field"
          v-model="password"
          type="password"
          autocomplete="new-password"
          required
          class="input"
        />
      </FormField>
      <FormField v-slot="field" label="New password again">
        <input
          v-bind="field"
          v-model="repeated"
          type="password"
          autocomplete="new-password"
          required
          class="input"
        />
      </FormField>
      <AlertBox v-if="error">{{ error }}</AlertBox>
      <button class="button button-primary" :aria-disabled="busy">
        Change password
      </button>
    </form>
  </section>
</template>
