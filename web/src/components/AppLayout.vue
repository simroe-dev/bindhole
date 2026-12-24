<script setup lang="ts">
import { computed, watch } from "vue";
import { useRoute } from "vue-router";
import { theme } from "../lib/theme";
import { useTask } from "../lib/task";
import { useAuthStore } from "../stores/auth";
import { useBindStore } from "../stores/bind";
import PendingChanges from "./PendingChanges.vue";

const route = useRoute();
const auth = useAuthStore();
const bind = useBindStore();

const links = [
  { to: "/", label: "Dashboard" },
  { to: "/zones", label: "Zones" },
  { to: "/queries", label: "Queries" },
  { to: "/settings", label: "Settings" },
];
const isCurrent = (to: string) =>
  to === "/" ? route.path === "/" : route.path.startsWith(to);

const status = computed(() => {
  if (!bind.info) return { text: "BIND", color: "bg-muted" };
  return bind.info.named.reachable
    ? { text: "BIND is running", color: "bg-good" }
    : { text: "BIND is not reachable", color: "bg-bad" };
});
watch(
  () => route.path,
  () => bind.load(),
  { immediate: true },
);

// A new page load, so that nothing of the session stays in memory.
const { error, run: logout } = useTask(async () => {
  await auth.logout();
  location.assign("/login");
});
</script>

<template>
  <div class="min-h-dvh md:grid md:grid-cols-[14rem_minmax(0,1fr)]">
    <header
      class="flex flex-wrap items-center gap-x-4 gap-y-2 border-b border-line bg-panel p-3 md:sticky md:top-0 md:h-dvh md:flex-col md:items-stretch md:border-r md:border-b-0 md:p-4"
    >
      <RouterLink
        to="/"
        class="flex items-center gap-2 text-lg font-semibold text-ink hover:no-underline md:mb-4 md:px-3"
      >
        <img src="/favicon.svg" alt="" class="size-6" />
        bindhole
      </RouterLink>

      <nav aria-label="Pages" class="flex gap-1 md:flex-col">
        <RouterLink
          v-for="link in links"
          :key="link.to"
          :to="link.to"
          class="rounded-md px-2 py-1.5 text-sm font-medium hover:bg-raised hover:no-underline sm:px-3"
          :class="isCurrent(link.to) ? 'bg-raised text-ink' : 'text-muted'"
        >
          {{ link.label }}
        </RouterLink>
      </nav>

      <div
        class="ml-auto flex flex-wrap items-center gap-2 text-sm md:mt-auto md:ml-0 md:flex-col md:items-stretch"
      >
        <p class="flex items-center gap-2 text-muted md:px-3">
          <span class="size-2 rounded-full" :class="status.color"></span>
          {{ status.text }}
        </p>
        <p v-if="auth.isViewer" class="text-muted md:px-3">
          This login can only look.
        </p>
        <button
          type="button"
          class="button"
          @click="theme = theme === 'dark' ? 'light' : 'dark'"
        >
          {{ theme === "dark" ? "Light colours" : "Dark colours" }}
        </button>
        <button type="button" class="button" @click="logout()">Log out</button>
        <p v-if="error" role="alert" class="text-bad">{{ error }}</p>
        <p v-if="bind.info" class="hidden text-muted md:block md:px-3">
          bindhole {{ bind.info.version }}
        </p>
      </div>
    </header>

    <main class="mx-auto w-full max-w-6xl p-4 md:p-8">
      <PendingChanges />
      <!-- The page of another zone has to start from the beginning. So does one
        whose data has changed by what arrived from other servers. -->
      <RouterView :key="`${String(route.params.zone)} ${bind.arrived}`" />
    </main>
  </div>
</template>
