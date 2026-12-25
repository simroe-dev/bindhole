import { defineStore } from "pinia";
import { computed, ref } from "vue";
import { api } from "../api";
import type { BindCommand } from "../api/types";
import { useLoad } from "../lib/task";

// A cluster applies the changes of other servers after it has answered a
// reload, so it takes a few looks until none wait any more.
const arrivalLooks = 60;
const arrivalPauseMs = 500;

/** The state of named and its commands. To be loaded after each change. */
export const useBindStore = defineStore("bind", () => {
  const { data: info, error, load } = useLoad(api.getInfo);

  // What named must still do for changes, whoever made them. A reconfig is
  // faster than a reload, but does not read the records of known zones again.
  const pending = computed(() => info.value?.pending || null);
  // Counts the applies that brought in changes of other servers, so that the
  // page shows them.
  const arrived = ref(0);

  async function run(command: BindCommand): Promise<void> {
    await api.control(command);
    await load();
  }

  /** Waits until no changes of other servers wait, or gives up. */
  async function awaitArrival(): Promise<void> {
    for (let i = 0; i < arrivalLooks && info.value?.waiting?.length; i++) {
      await new Promise((resolve) => setTimeout(resolve, arrivalPauseMs));
      await load();
    }
  }

  return { info, error, load, pending, arrived, run, awaitArrival };
});
