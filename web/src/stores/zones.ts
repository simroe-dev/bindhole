import { defineStore } from "pinia";
import { computed } from "vue";
import { api } from "../api";
import type { NewZone, Zone } from "../api/types";
import { useLoad } from "../lib/task";
import { useBindStore } from "./bind";

/** The list of all zones. */
export const useZonesStore = defineStore("zones", () => {
  const { data: zones, error, load } = useLoad(api.listZones);

  const broken = computed(
    () => zones.value?.filter((z) => z.error !== undefined) ?? [],
  );
  const records = computed(
    () =>
      zones.value?.reduce(
        (sum, z) => sum + (z.error === undefined ? z.records : 0),
        0,
      ) ?? 0,
  );

  async function create(zone: NewZone): Promise<Zone> {
    const created = await api.createZone(zone);
    // named may still have a deleted zone of this name, which a reconfig keeps.
    useBindStore().changed("reload");
    return created;
  }

  async function remove(name: string): Promise<void> {
    await api.deleteZone(name);
    useBindStore().changed("reconfig");
    await load();
  }

  async function restore(name: string, version: string): Promise<void> {
    await api.restoreVersion(name, version);
    // A reload also covers a deleted zone, as named reads named.conf again.
    useBindStore().changed("reload");
  }

  return { zones, error, load, broken, records, create, remove, restore };
});
