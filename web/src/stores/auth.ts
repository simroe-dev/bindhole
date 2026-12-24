import { defineStore } from "pinia";
import { computed, ref } from "vue";
import { api } from "../api";
import { setCsrfToken, type Session } from "../api/client";

export const useAuthStore = defineStore("auth", () => {
  const session = ref<Session>({ valid: false });
  const loggedIn = computed(() => session.value.valid);
  const isViewer = computed(() => session.value.role === "viewer");
  let asked = false;

  function use(next: Session): void {
    asked = true;
    session.value = next;
    setCsrfToken(next.csrf ?? "");
  }

  /** After a page load only bindholed knows: scripts cannot read the cookie. */
  async function check(): Promise<boolean> {
    if (!asked) use(await api.getSession());
    return loggedIn.value;
  }

  async function login(password: string): Promise<void> {
    use(await api.login(password));
  }

  async function logout(): Promise<void> {
    await api.logout();
    use({ valid: false });
  }

  /** Changes the password, which ends all sessions. */
  async function setPassword(current: string, password: string) {
    await api.setPassword(current, password);
    use({ valid: false });
  }

  return { loggedIn, isViewer, check, login, logout, setPassword };
});
