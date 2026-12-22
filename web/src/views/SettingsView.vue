<script setup lang="ts">
import { onMounted } from "vue";
import BindControls from "../components/BindControls.vue";
import OptionsForm from "../components/OptionsForm.vue";
import PasswordForm from "../components/PasswordForm.vue";
import { useConfigStore } from "../stores/config";

onMounted(useConfigStore().load);
</script>

<template>
  <h1 class="mb-6">Settings</h1>
  <div class="space-y-6">
    <BindControls />
    <OptionsForm />
    <PasswordForm />
  </div>
</template>
