import { ref, watchEffect } from "vue";

const storageKey = "bindhole.theme";

/** The colour theme, see style.css: dark until someone changes it. */
export const theme = ref<"dark" | "light">(
  localStorage.getItem(storageKey) === "light" ? "light" : "dark",
);

watchEffect(() => {
  document.documentElement.dataset.theme = theme.value;
  localStorage.setItem(storageKey, theme.value);
});
