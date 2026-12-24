import { getSession, request, type Cause, type Session } from "./client";
import type {
  Answer,
  BindCommand,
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

/** The REST API of bindholed, as in docs/api.md and docs/features.md. */
export const api = {
  getSession,
  login: async (password: string) =>
    (await request<{ session: Session }>("POST", "/auth", { password }))
      .session,
  logout: () => request<void>("DELETE", "/auth"),
  setPassword: (current: string, password: string) =>
    request<void>("PUT", "/auth/password", {
      current_password: current,
      password,
    }),

  getInfo: (cause?: Cause) => request<Info>("GET", "/info", undefined, cause),
  control: (command: BindCommand) => request<void>("POST", `/bind/${command}`),
  getConfig: () => request<NamedConfig>("GET", "/config/named"),
  setOptions: (options: Partial<NamedOptions>) =>
    request<NamedConfig>("PUT", "/config/named", { options }),

  getStatistics: (zone = "", cause?: Cause) =>
    request<Statistics>("GET", `/statistics${ofZone(zone)}`, undefined, cause),
  setStatistics: (enabled: boolean) =>
    request<void>("PUT", "/statistics", { enabled }),
  getQueryLog: (zone = "") =>
    request<QueryLog>("GET", `/querylog${ofZone(zone)}`),
  setQueryLog: (enabled: boolean) =>
    request<void>("PUT", "/querylog", { enabled }),

  listZones: async () =>
    (await request<{ zones: ZoneItem[] }>("GET", "/zones")).zones,
  createZone: (zone: NewZone) => request<Zone>("POST", "/zones", zone),
  getZone: (zone: string) => request<Zone>("GET", zonePath(zone)),
  updateZone: (zone: string, change: ZoneInput) =>
    request<Zone>("PUT", zonePath(zone), change),
  deleteZone: (zone: string) => request<void>("DELETE", zonePath(zone)),

  listDeletedZones: async () =>
    (await request<{ zones: string[] }>("GET", "/deleted-zones")).zones,
  getHistory: (zone: string, before?: string) =>
    request<ZoneHistory>(
      "GET",
      `${zonePath(zone)}/history` +
        (before ? `?before=${encodeURIComponent(before)}` : ""),
    ),
  restoreVersion: (zone: string, version: string) =>
    request<Zone>(
      "POST",
      `${zonePath(zone)}/history/${encodeURIComponent(version)}/restore`,
    ),

  listRecords: async (zone: string) =>
    (
      await request<{ records: DnsRecord[] }>(
        "GET",
        `${zonePath(zone)}/records`,
      )
    ).records,
  addRecord: (zone: string, record: RecordInput) =>
    request<DnsRecord>("POST", `${zonePath(zone)}/records`, record),
  replaceRecord: (zone: string, id: string, record: RecordInput) =>
    request<DnsRecord>("PUT", recordPath(zone, id), record),
  deleteRecord: (zone: string, id: string) =>
    request<void>("DELETE", recordPath(zone, id)),
  changeRecords: (zone: string, changes: RecordChange[]) =>
    request<{ records: DnsRecord[] }>(
      "POST",
      `${zonePath(zone)}/records:batch`,
      { changes },
    ),

  listLocks: async (zone: string) =>
    (await request<{ locks: RecordLock[] }>("GET", `${zonePath(zone)}/locks`))
      .locks,
  lockRecords: (zone: string, lock: RecordLock) =>
    request<RecordLock>("POST", `${zonePath(zone)}/locks`, lock),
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
