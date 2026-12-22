import { ref, shallowRef } from "vue";

/** An error with a message for the user. Any other one is a bug. */
export class UserError extends Error {}

function messageOf(error: unknown): string {
  if (!(error instanceof UserError)) console.error(error);
  return error instanceof Error ? error.message : String(error);
}

/**
 * Wraps something that takes a while and can fail, for a button or a form. A
 * second click while it runs does nothing.
 */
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
 * Wraps a request for data that are on display. They stay there during the next
 * load. If several run at the same time, only the one that started last counts, as
 * the others may be from before a change.
 */
export function useLoad<T>(request: () => Promise<T>) {
  const data = shallowRef<T>();
  const error = ref("");
  let latest = 0;

  async function load(): Promise<void> {
    const mine = ++latest;
    try {
      const answer = await request();
      if (mine !== latest) return;
      data.value = answer;
      error.value = "";
    } catch (e) {
      if (mine === latest) error.value = messageOf(e);
    }
  }

  return { data, error, load };
}
