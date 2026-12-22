import {
  createRouter,
  createWebHistory,
  type RouteRecordRaw,
  type RouterHistory,
} from "vue-router";
import AppLayout from "../components/AppLayout.vue";
import { useAuthStore } from "../stores/auth";
import DashboardView from "../views/DashboardView.vue";
import LoginView from "../views/LoginView.vue";
import SettingsView from "../views/SettingsView.vue";
import ZoneDetailView from "../views/ZoneDetailView.vue";
import ZoneHistoryView from "../views/ZoneHistoryView.vue";
import ZonesView from "../views/ZonesView.vue";

const routes: RouteRecordRaw[] = [
  { path: "/login", name: "login", component: LoginView },
  {
    path: "/",
    component: AppLayout,
    children: [
      { path: "", name: "dashboard", component: DashboardView },
      { path: "zones", name: "zones", component: ZonesView },
      {
        path: "zones/:zone",
        name: "zone",
        component: ZoneDetailView,
        props: true,
      },
      {
        path: "zones/:zone/history",
        name: "history",
        component: ZoneHistoryView,
        props: true,
      },
      { path: "settings", name: "settings", component: SettingsView },
    ],
  },
  { path: "/:unknown(.*)*", redirect: "/" },
];

const titles: Record<string, string> = {
  login: "Log in",
  zones: "Zones",
  settings: "Settings",
};

export function createAppRouter(history: RouterHistory = createWebHistory()) {
  const router = createRouter({ history, routes });

  // This is for convenience. It is bindholed that keeps others out.
  router.beforeEach(async (to) => {
    // If there is no answer, the login page is the best place to find out why.
    const loggedIn = await useAuthStore()
      .check()
      .catch(() => false);
    if (to.name === "login") return loggedIn ? startPage(to.query.next) : true;
    return loggedIn || loginPage(to.fullPath);
  });

  router.afterEach((to) => {
    const title = to.params.zone ?? titles[String(to.name)];
    document.title = title ? `${String(title)} – bindhole` : "bindhole";
  });

  return router;
}

/** Returns the login page, with the page to show after the login. */
export function loginPage(next: string) {
  return { name: "login", query: next === "/" ? {} : { next } };
}

/**
 * Returns the page to show after the login. The query is part of the address, so
 * anyone can send a link with it. The router only goes to pages of this UI.
 */
export function startPage(next: unknown): string {
  return typeof next === "string" && next.startsWith("/") ? next : "/";
}
