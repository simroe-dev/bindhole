import { defineStore } from "pinia";
import { computed } from "vue";
import { api, type ZoneApi } from "../api";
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

  async function create(zone: NewZone, via: ZoneApi): Promise<Zone> {
    const created = await via.createZone(zone);
    void useBindStore().load();
    return created;
  }

  async function remove(name: string, via: ZoneApi): Promise<void> {
    await via.deleteZone(name);
    void useBindStore().load();
    await load();
  }

  async function restore(
    name: string,
    version: string,
    via: ZoneApi,
  ): Promise<void> {
    await via.restoreVersion(name, version);
    void useBindStore().load();
  }

  return { zones, error, load, broken, records, create, remove, restore };
});
