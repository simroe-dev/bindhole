import { ref, watchEffect } from "vue";

const storageKey = "bindhole.theme";

/** The colours of the UI, see style.css. They are dark until someone changes it. */
export const theme = ref<"dark" | "light">(
  localStorage.getItem(storageKey) === "light" ? "light" : "dark",
);

watchEffect(() => {
  document.documentElement.dataset.theme = theme.value;
  localStorage.setItem(storageKey, theme.value);
});
