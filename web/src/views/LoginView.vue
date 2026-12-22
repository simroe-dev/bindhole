<script setup lang="ts">
import { ref } from "vue";
import { useRoute, useRouter } from "vue-router";
import AlertBox from "../components/AlertBox.vue";
import FormField from "../components/FormField.vue";
import { useTask } from "../lib/task";
import { startPage } from "../router";
import { useAuthStore } from "../stores/auth";

const route = useRoute();
const router = useRouter();
const auth = useAuthStore();

const password = ref("");
const { busy, error, run } = useTask(async () => {
  await auth.login(password.value);
  await router.push(startPage(route.query.next));
});
</script>

<template>
  <main class="grid min-h-dvh place-items-center p-4">
    <form class="panel w-full max-w-sm space-y-4 p-6" @submit.prevent="run()">
      <h1 class="flex items-center gap-2">
        <img src="/favicon.svg" alt="" class="size-7" />
        bindhole
      </h1>
      <FormField v-slot="field" label="Password">
        <input
          v-bind="field"
          v-model="password"
          type="password"
          autocomplete="current-password"
          required
          autofocus
          class="input"
        />
      </FormField>
      <AlertBox v-if="error">{{ error }}</AlertBox>
      <button class="button button-primary w-full" :aria-disabled="busy">
        Log in
      </button>
    </form>
  </main>
</template>
