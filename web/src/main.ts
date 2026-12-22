import { createPinia } from "pinia";
import { createApp } from "vue";
import { onSessionLost } from "./api/client";
import App from "./App.vue";
import { createAppRouter, loginPage } from "./router";
import "./style.css";

const router = createAppRouter();

// This loads the page again instead of only changing the route. If bindholed was
// replaced by a new version, which ends all sessions, this also gets its new UI.
onSessionLost(() => {
  const next = router.currentRoute.value.fullPath;
  location.assign(router.resolve(loginPage(next)).href);
});

createApp(App).use(createPinia()).use(router).mount("#app");
