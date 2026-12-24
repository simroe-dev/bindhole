<script setup lang="ts">
import { onMounted } from "vue";
import BindControls from "../components/BindControls.vue";
import OptionsForm from "../components/OptionsForm.vue";
import PasswordForm from "../components/PasswordForm.vue";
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
    <PasswordForm v-if="!auth.isViewer" />
  </div>
</template>
