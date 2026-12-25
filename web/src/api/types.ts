// What bindholed sends and accepts, see the structs in engine/internal. web/tests/api-answers.ts
// checks them against its answers.

/** A zone in the list of all zones, or why bindhole cannot read it. */
export type ZoneItem =
  | { name: string; error: string }
  | { name: string; error?: undefined; serial: number; records: number };

export interface SoaInput {
  mname: string;
  rname: string;
  refresh: number;
  retry: number;
  expire: number;
  minimum: number;
}

export interface Zone {
  name: string;
  file: string;
  default_ttl: number;
  soa: SoaInput & { serial: number };
  records: number;
  warnings: string[];
}

/** A change of the zone settings. What is not in it stays the same. */
export interface ZoneInput {
  default_ttl?: number;
  soa?: Partial<SoaInput>;
}

/** A new zone: with its settings and first records, or from a zone file. */
export type NewZone = { name: string } & (
  (ZoneInput & { records: RecordInput[] }) | { file: string }
);

/** Keeps the records of one name and type as they are. */
export interface RecordLock {
  name: string; // without the zone, "@" for the zone itself
  type: string;
  comment?: string;
}

export interface RecordInput {
  name: string; // without the zone, "@" for the zone itself
  ttl: number | null; // null for the default TTL of the zone
  type: string;
  data: string[]; // what follows the type in a zone file, word by word
}

/** One change of a batch, see docs/api.md. The UI needs only these two. */
export type RecordChange =
  | { action: "delete"; id: string }
  | { action: "replace"; id: string; record: RecordInput };

export interface DnsRecord extends RecordInput {
  id: string; // depends on the content, so it changes with it
  read_only?: boolean;
  lock?: RecordLock; // that keeps the record as it is
  problem?: string; // what about it breaks a guardrail
}

/** A change of a zone, and the zone as it was until then. */
export interface ZoneVersion {
  id: string;
  replaced: string; // when the change came
  serial: number; // of the zone before the change
  added: DnsRecord[]; // by the change
  removed: DnsRecord[]; // by the change
  settings: boolean; // the change was to the zone settings, too
  deletion: boolean; // the change deleted the zone
  unreadable?: boolean; // bindhole cannot read what the change led to
}

export interface ZoneHistory {
  deleted: boolean; // the zone is gone, but can be restored
  broken?: string; // why bindhole cannot read the zone
  versions: ZoneVersion[]; // the newest first
  more: boolean; // there are older versions
}

export type NamedStatus =
  | { reachable: false; error: string }
  | {
      reachable: true;
      version: string;
      config_file: string;
      boot_time?: string;
      last_configured?: string;
      zones: number; // with the automatic ones
      automatic_zones: number;
      last_reload: string; // "done", "in progress" or "failed"
      query_logging: boolean;
    };

export interface Info {
  version: string;
  named: NamedStatus;
  pending: "" | "reload" | "reconfig"; // before BIND uses all changes
  waiting?: string[]; // changes of other servers of a cluster that wait
}

/** A server of a cluster. */
export interface Member {
  id: string;
  name: string;
  url: string;
  self?: boolean;
  last_contact?: string;
  problem?: string; // why they do not sync
}

/** A change that another one replaced without having seen it. */
export interface Conflict {
  id: string;
  kind:
    | "records"
    | "lock"
    | "settings"
    | "zone"
    | "replaced" // a zone as it was before its server joined
    | "option"
    | "password"
    | "defaults";
  zone?: string;
  name?: string; // of records and locks
  type?: string;
  option?: string; // of BIND, or the login of a password
  lost: unknown; // see docs/api.md
  served: unknown;
  server: string; // whose change it was
  time: string;
  usable: boolean; // it can be used instead
}

/** The servers that share their zones with this one. */
export interface Cluster {
  cluster: boolean;
  id?: string; // of this server
  removed?: boolean; // this server, from the cluster
  members: Member[];
  waiting: string[]; // zones and options that wait for an apply here
  problems: Record<string, string>;
  conflicts: Conflict[];
}

export type BindCommand = "reload" | "reconfig" | "restart";

export interface Listen {
  port: number | null;
  addresses: string[];
}

/** How often named answers one network with the same answer, and no more. */
export interface RateLimit {
  responses_per_second: number;
  log_only: boolean; // only log what it would drop
}

/** The options of named that bindhole can edit. null means that one is not set. */
export interface NamedOptions {
  "listen-on": Listen | null;
  "listen-on-v6": Listen | null;
  "allow-query": string[] | null;
  "allow-transfer": string[] | null;
  recursion: boolean | null;
  "allow-recursion": string[] | null;
  version: string | null; // "none" for no answer at all
  hostname: string | null; // the same
  "server-id": string | null; // the same, or "hostname" for the server's name
  "rate-limit": RateLimit | null;
}

/** What a new zone gets where the request for it says nothing. */
export interface ZoneDefaults {
  name_servers: string[]; // full names, like ns1.example.com.
  rname: string; // the admin's mail address as a name, or ""
  default_ttl: number;
  refresh: number;
  retry: number;
  expire: number;
  minimum: number;
}

/** A record as named answers it. */
export interface AnsweredRecord {
  name: string;
  ttl: number;
  type: string;
  data: string;
}

/** What named answers to one query of this server. */
export interface Answer {
  server: string; // that was asked, like 127.0.0.1:53
  status: string; // like NOERROR or NXDOMAIN
  authoritative: boolean; // false for a referral to another server
  records: AnsweredRecord[];
  authority: AnsweredRecord[]; // without records: the SOA or NS records
}

export interface NamedConfig {
  file: string;
  // querylog is not for the settings: the Query log page turns it on and off.
  options: Partial<NamedOptions> & { querylog?: boolean | null };
  read_only: Partial<Record<keyof NamedOptions, string>>; // the others, as text
  warnings: string[];
  closed_by_default: (keyof NamedOptions)[]; // saving null closes these
}

/** The queries that BIND has answered for a zone since it started. */
export interface ZoneCounts {
  queries: number;
  nxdomain: number; // for names that do not exist
  types: Record<string, number>; // by record type
}

/** The queries that came in the five minutes before a time. */
export interface TrafficPoint {
  time: string;
  queries: number;
}

/**
 * What bindholed knows of the queries. The counts are missing if statistics are
 * off, or if BIND gives none.
 */
export type Statistics = {
  enabled: boolean;
  error?: string; // why there are no counts
  history: TrafficPoint[]; // of the last day, of all zones or the one asked for
} & (
  | {
      since: string; // when BIND started
      queries: number;
      types: Record<string, number>; // by record type
      responses: Record<string, number>; // by response code
      zones: Record<string, ZoneCounts>; // the counted ones
    }
  | { zones?: undefined }
);

/** A line of the query log. */
export interface LoggedQuery {
  time: string;
  client: string; // its address
  name: string;
  type: string;
  flags: string; // like +E(0)K
}

export interface QueryLog {
  enabled: boolean;
  error?: string;
  queries: LoggedQuery[]; // the newest first
}
