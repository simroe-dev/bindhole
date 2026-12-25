import { getSession, request, type Cause, type Session } from "./client";
import type {
  Answer,
  BindCommand,
  Cluster,
  DnsRecord,
  Info,
  NamedConfig,
  NamedOptions,
  NewZone,
  QueryLog,
  RecordChange,
  RecordInput,
  RecordLock,
  Statistics,
  Zone,
  ZoneDefaults,
  ZoneHistory,
  ZoneInput,
  ZoneItem,
} from "./types";

const zonePath = (zone: string) => `/zones/${encodeURIComponent(zone)}`;
const recordPath = (zone: string, id: string) =>
  `${zonePath(zone)}/records/${encodeURIComponent(id)}`;
// For all zones without a name.
const ofZone = (zone: string) =>
  zone ? `?${new URLSearchParams({ zone })}` : "";

// The changes of zones that a guardrail can refuse; the query confirms them.
// Exemption: no result type, as ZoneApi is the one that this has.
function zoneChanges(query: string) {
  return {
    createZone: (zone: NewZone) =>
      request<Zone>("POST", `/zones${query}`, { body: zone }),
    deleteZone: (zone: string) =>
      request<void>("DELETE", `${zonePath(zone)}${query}`),
    restoreVersion: (zone: string, version: string) =>
      request<Zone>(
        "POST",
        `${zonePath(zone)}/history/${encodeURIComponent(version)}/restore${query}`,
      ),
    addRecord: (zone: string, record: RecordInput) =>
      request<DnsRecord>("POST", `${zonePath(zone)}/records${query}`, {
        body: record,
      }),
    replaceRecord: (zone: string, id: string, record: RecordInput) =>
      request<DnsRecord>("PUT", `${recordPath(zone, id)}${query}`, {
        body: record,
      }),
    deleteRecord: (zone: string, id: string) =>
      request<void>("DELETE", `${recordPath(zone, id)}${query}`),
    useConflict: (id: string) =>
      request<void>(
        "POST",
        `/cluster/conflicts/${encodeURIComponent(id)}/use${query}`,
      ),
    changeRecords: (zone: string, changes: RecordChange[]) =>
      request<{ records: DnsRecord[] }>(
        "POST",
        `${zonePath(zone)}/records:batch${query}`,
        { body: { changes } },
      ),
  };
}

export type ZoneApi = ReturnType<typeof zoneChanges>;
export const zoneApi = zoneChanges("");
/** The same changes, confirmed by the user after a guardrail refused them. */
export const confirmedZoneApi = zoneChanges("?ignore_guardrails=true");

/** The REST API of bindholed, as in docs/api.md and docs/features.md. */
export const api = {
  getSession,
  login: async (password: string) =>
    (
      await request<{ session: Session }>("POST", "/auth", {
        body: { password },
      })
    ).session,
  logout: () => request<void>("DELETE", "/auth"),
  setPassword: (current: string, password: string) =>
    request<void>("PUT", "/auth/password", {
      body: { current_password: current, password },
    }),

  getInfo: (cause?: Cause) => request<Info>("GET", "/info", { cause }),
  control: (command: BindCommand) => request<void>("POST", `/bind/${command}`),
  getConfig: () => request<NamedConfig>("GET", "/config/named"),
  setOptions: (options: Partial<NamedOptions>) =>
    request<NamedConfig>("PUT", "/config/named", { body: { options } }),

  getCluster: () => request<Cluster>("GET", "/cluster"),
  inviteServer: () =>
    request<{ join: string; expires: string }>("POST", "/cluster/invite", {
      body: {},
    }),
  removeServer: (id: string) =>
    request<void>("DELETE", `/cluster/members/${encodeURIComponent(id)}`),
  dismissConflict: (id: string) =>
    request<void>("DELETE", `/cluster/conflicts/${encodeURIComponent(id)}`),

  getStatistics: (zone = "", cause?: Cause) =>
    request<Statistics>("GET", `/statistics${ofZone(zone)}`, { cause }),
  setStatistics: (enabled: boolean) =>
    request<void>("PUT", "/statistics", { body: { enabled } }),
  getQueryLog: (zone = "") =>
    request<QueryLog>("GET", `/querylog${ofZone(zone)}`),
  setQueryLog: (enabled: boolean) =>
    request<void>("PUT", "/querylog", { body: { enabled } }),

  listZones: async () =>
    (await request<{ zones: ZoneItem[] }>("GET", "/zones")).zones,
  getZoneDefaults: () => request<ZoneDefaults>("GET", "/zone-defaults"),
  setZoneDefaults: (defaults: ZoneDefaults) =>
    request<ZoneDefaults>("PUT", "/zone-defaults", { body: defaults }),
  getZone: (zone: string) => request<Zone>("GET", zonePath(zone)),
  updateZone: (zone: string, change: ZoneInput) =>
    request<Zone>("PUT", zonePath(zone), { body: change }),

  listDeletedZones: async () =>
    (await request<{ zones: string[] }>("GET", "/deleted-zones")).zones,
  getHistory: (zone: string, before?: string) =>
    request<ZoneHistory>(
      "GET",
      `${zonePath(zone)}/history` +
        (before ? `?before=${encodeURIComponent(before)}` : ""),
    ),

  listRecords: async (zone: string) =>
    (
      await request<{ records: DnsRecord[] }>(
        "GET",
        `${zonePath(zone)}/records`,
      )
    ).records,

  listLocks: async (zone: string) =>
    (await request<{ locks: RecordLock[] }>("GET", `${zonePath(zone)}/locks`))
      .locks,
  lockRecords: (zone: string, lock: RecordLock) =>
    request<RecordLock>("POST", `${zonePath(zone)}/locks`, { body: lock }),
  unlockRecords: (zone: string, { name, type }: RecordLock) =>
    request<void>(
      "DELETE",
      `${zonePath(zone)}/locks?${new URLSearchParams({ name, type })}`,
    ),
  testRecord: (zone: string, name: string, type: string) =>
    request<Answer>(
      "GET",
      `${zonePath(zone)}/answer?${new URLSearchParams({ name, type })}`,
    ),
  // For a link: the browser then saves the file, with the session's cookie.
  zoneFileUrl: (zone: string) => `/api${zonePath(zone)}/file`,
};
