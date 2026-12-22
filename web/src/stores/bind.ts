import { defineStore } from "pinia";
import { ref, watch } from "vue";
import { api } from "../api";
import type { BindCommand } from "../api/types";
import { useLoad } from "../lib/task";

type Pending = "reload" | "reconfig" | null;

const storageKey = "bindhole.pending";
// Gets a new value with each change, in whatever tab it was made. The other key
// does not tell that, as a second change can leave its value as it is.
const lastChangeKey = "bindhole.change";

function stored(): Pending {
  const value = localStorage.getItem(storageKey);
  return value === "reload" || value === "reconfig" ? value : null;
}

/** The state of named, and the commands for it. */
export const useBindStore = defineStore("bind", () => {
  const { data: info, error, load } = useLoad(api.getInfo);

  // What named has to do before it uses all changes that were made in this
  // browser. A reload covers everything. A reconfig is faster, but does not read
  // the records of known zones again.
  const pending = ref(stored());
  watch(pending, (value) => localStorage.setItem(storageKey, value ?? ""));
  window.addEventListener("storage", () => (pending.value = stored())); // other tabs

  /** Has to be called after each change, with what named needs to notice it. */
  function changed(needs: "reload" | "reconfig"): void {
    localStorage.setItem(lastChangeKey, String(Math.random()));
    if (pending.value !== "reload") pending.value = needs;
  }

  async function run(command: BindCommand): Promise<void> {
    const before = localStorage.getItem(lastChangeKey);
    await api.control(command);
    const enough = command !== "reconfig" || pending.value === "reconfig";
    // named may have missed a change that was made in the meantime.
    const changedSince = localStorage.getItem(lastChangeKey) !== before;
    if (enough && !changedSince) pending.value = null;
    await load();
  }

  return { info, error, load, pending, changed, run };
});
