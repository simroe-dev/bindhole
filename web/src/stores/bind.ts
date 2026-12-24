import { defineStore } from "pinia";
import { computed, ref } from "vue";
import { api } from "../api";
import type { BindCommand } from "../api/types";
import { useLoad } from "../lib/task";

/** The state of named, and the commands for it. Has to be loaded after each change. */
export const useBindStore = defineStore("bind", () => {
  const { data: info, error, load } = useLoad(api.getInfo);

  // What named must still do for changes, whoever made them. A reconfig is faster
  // than a reload, but does not read the records of known zones again.
  const pending = computed(() => info.value?.pending || null);
  // Counts the applies that brought in changes of other servers, so that the
  // page shows them.
  const arrived = ref(0);

  async function run(command: BindCommand): Promise<void> {
    await api.control(command);
    await load();
  }

  return { info, error, load, pending, arrived, run };
});
