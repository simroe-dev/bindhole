import { ref, shallowRef } from "vue";

/** An error with a message for the user. Any other one is a bug. */
export class UserError extends Error {}

function messageOf(error: unknown): string {
  if (!(error instanceof UserError)) console.error(error);
  return error instanceof Error ? error.message : String(error);
}

/** For buttons and forms: runs a slow task that can fail, one at a time. */
export function useTask<Args extends unknown[]>(
  task: (...args: Args) => Promise<unknown>,
) {
  const busy = ref(false);
  const error = ref("");

  async function run(...args: Args): Promise<void> {
    if (busy.value) return;
    busy.value = true;
    error.value = "";
    try {
      await task(...args);
    } catch (e) {
      error.value = messageOf(e);
    } finally {
      busy.value = false;
    }
  }

  return { busy, error, run };
}

/**
 * Loads data on display, which stay during a reload. Only the load started last
 * counts, as the others may be from before a change.
 */
export function useLoad<T, Args extends unknown[]>(
  request: (...args: Args) => Promise<T>,
) {
  const data = shallowRef<T>();
  const error = ref("");
  let latest = 0;

  async function load(...args: Args): Promise<void> {
    const mine = ++latest;
    try {
      const answer = await request(...args);
      if (mine !== latest) return;
      data.value = answer;
      error.value = "";
    } catch (e) {
      if (mine === latest) error.value = messageOf(e);
    }
  }

  return { data, error, load };
}
