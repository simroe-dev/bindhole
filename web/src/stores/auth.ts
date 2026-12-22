import { defineStore } from "pinia";
import { ref } from "vue";
import { api } from "../api";
import { setCsrfToken, type Session } from "../api/client";

export const useAuthStore = defineStore("auth", () => {
  const loggedIn = ref(false);
  let asked = false;

  function use(session: Session): void {
    asked = true;
    loggedIn.value = session.valid;
    setCsrfToken(session.csrf ?? "");
  }

  /**
   * Tells whether this browser is logged in. After a page load only bindholed
   * knows, as scripts cannot read the session cookie.
   */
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

  return { loggedIn, check, login, logout, setPassword };
});
