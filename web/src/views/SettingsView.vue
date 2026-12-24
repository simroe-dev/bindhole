<script setup lang="ts">
import { onMounted } from "vue";
import BindControls from "../components/BindControls.vue";
import OptionsForm from "../components/OptionsForm.vue";
import PasswordForm from "../components/PasswordForm.vue";
import ZoneDefaultsForm from "../components/ZoneDefaultsForm.vue";
import { useAuthStore } from "../stores/auth";
import { useConfigStore } from "../stores/config";

const auth = useAuthStore();
onMounted(useConfigStore().load);
</script>

<template>
  <h1 class="mb-6">Settings</h1>
  <div class="space-y-6">
    <BindControls v-if="!auth.isViewer" />
    <OptionsForm />
    <ZoneDefaultsForm />
    <section class="panel space-y-3">
      <h2>Servers</h2>
      <p class="hint">
        Other bindhole servers can share the zones, DNS options and web
        passwords of this one.
      </p>
      <RouterLink :to="{ name: 'servers' }" class="button inline-block">
        Manage servers
      </RouterLink>
    </section>
    <PasswordForm v-if="!auth.isViewer" />
  </div>
</template>
