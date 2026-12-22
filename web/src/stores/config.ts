import { defineStore } from "pinia";
import { api } from "../api";
import type { NamedOptions } from "../api/types";
import { useLoad } from "../lib/task";
import { useBindStore } from "./bind";

/** The options of named. */
export const useConfigStore = defineStore("config", () => {
  const { data: config, error, load } = useLoad(api.getConfig);

  async function save(changes: Partial<NamedOptions>): Promise<void> {
    config.value = await api.setOptions(changes);
    useBindStore().changed("reconfig");
  }

  return { config, error, load, save };
});
