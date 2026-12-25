// Answers of the API, written by make web-answers. Do not edit.

import type { Session } from "../src/api/client";
import type {
  Answer,
  Cluster,
  DnsRecord,
  Info,
  NamedConfig,
  QueryLog,
  RecordLock,
  Statistics,
  Zone,
  ZoneDefaults,
  ZoneHistory,
  ZoneItem,
} from "../src/api/types";

export const login: { session: Session } = {
  "session": {
    "valid": true,
    "csrf": "token",
    "validity": 1800,
    "role": "admin"
  }
};

export const session: { session: Session } = {
  "session": {
    "valid": true,
    "csrf": "token",
    "validity": 1800,
    "role": "admin"
  }
};

export const zones: { zones: ZoneItem[] } = {
  "zones": [
    {
      "name": "broken.test",
      "error": "bindhole cannot edit /var/lib/bind/broken.test.zone: line 1: a record without a TTL, and no $TTL before it."
    },
    {
      "name": "example.test",
      "serial": 7,
      "records": 4
    }
  ]
};

export const zone: Zone = {
  "name": "example.test",
  "file": "/var/lib/bind/example.test.zone",
  "default_ttl": 3600,
  "soa": {
    "mname": "ns.example.net.",
    "rname": "hostmaster.example.test.",
    "serial": 7,
    "refresh": 14400,
    "retry": 3600,
    "expire": 1209600,
    "minimum": 3600
  },
  "records": 4,
  "warnings": [
    "example.test/MX 'mail.example.test' has no address records (A or AAAA)"
  ]
};

export const record: DnsRecord = {
  "id": "c4b109c3b41d068d-0",
  "name": "lost",
  "ttl": 60,
  "type": "CNAME",
  "data": [
    "nowhere.example.test."
  ]
};

export const lock: RecordLock = {
  "name": "www",
  "type": "A",
  "comment": "x"
};

export const locks: { locks: RecordLock[] } = {
  "locks": [
    {
      "name": "www",
      "type": "A",
      "comment": "x"
    }
  ]
};

export const records: { records: DnsRecord[] } = {
  "records": [
    {
      "id": "f0829389a6c0be4d-0",
      "name": "@",
      "ttl": null,
      "type": "NS",
      "data": [
        "ns.example.net."
      ]
    },
    {
      "id": "8eb8d75d58ad0cd8-0",
      "name": "www",
      "ttl": 300,
      "type": "A",
      "data": [
        "192.0.2.1"
      ],
      "lock": {
        "name": "www",
        "type": "A",
        "comment": "x"
      }
    },
    {
      "id": "f38f525d241ae6c3-0",
      "name": "www",
      "ttl": 300,
      "type": "A",
      "data": [
        "192.0.2.2"
      ],
      "lock": {
        "name": "www",
        "type": "A",
        "comment": "x"
      }
    },
    {
      "id": "d94398bcd5f34702-0",
      "name": "www",
      "ttl": null,
      "type": "HINFO",
      "data": [
        "\"PC\"",
        "\"none\""
      ],
      "read_only": true
    },
    {
      "id": "c4b109c3b41d068d-0",
      "name": "lost",
      "ttl": 60,
      "type": "CNAME",
      "data": [
        "nowhere.example.test."
      ],
      "problem": "Points at nothing: the zone has no records for nowhere."
    }
  ]
};

export const changedRecords: { records: DnsRecord[] } = {
  "records": [
    {
      "id": "30589849af7311fd-0",
      "name": "new",
      "ttl": null,
      "type": "A",
      "data": [
        "192.0.2.9"
      ]
    }
  ]
};

export const history: ZoneHistory = {
  "deleted": false,
  "versions": [
    {
      "id": "20261201T120000.000000Z",
      "replaced": "2026-12-01T12:00:00Z",
      "serial": 8,
      "added": [
        {
          "id": "30589849af7311fd-0",
          "name": "new",
          "ttl": null,
          "type": "A",
          "data": [
            "192.0.2.9"
          ]
        }
      ],
      "removed": [],
      "settings": false,
      "deletion": false
    },
    {
      "id": "20261201T120000.000000Z",
      "replaced": "2026-12-01T12:00:00Z",
      "serial": 7,
      "added": [
        {
          "id": "c4b109c3b41d068d-0",
          "name": "lost",
          "ttl": 60,
          "type": "CNAME",
          "data": [
            "nowhere.example.test."
          ]
        }
      ],
      "removed": [],
      "settings": false,
      "deletion": false
    }
  ],
  "more": false
};

export const answer: Answer = {
  "server": "127.0.0.1:53",
  "status": "NOERROR",
  "authoritative": true,
  "records": [
    {
      "name": "www.example.test.",
      "ttl": 300,
      "type": "A",
      "data": "192.0.2.1"
    }
  ],
  "authority": []
};

export const zoneFromFile: Zone = {
  "name": "gone.test",
  "file": "/var/lib/bind/gone.test.zone",
  "default_ttl": 3600,
  "soa": {
    "mname": "ns.gone.test.",
    "rname": "hostmaster.gone.test.",
    "serial": 2,
    "refresh": 14400,
    "retry": 3600,
    "expire": 1209600,
    "minimum": 3600
  },
  "records": 2,
  "warnings": []
};

export const deletedZones: { zones: string[] } = {
  "zones": [
    "gone.test"
  ]
};

export const deletedHistory: ZoneHistory = {
  "deleted": true,
  "versions": [
    {
      "id": "20261201T120000.000000Z",
      "replaced": "2026-12-01T12:00:00Z",
      "serial": 2,
      "added": [],
      "removed": [
        {
          "id": "386528430475c9ce-0",
          "name": "@",
          "ttl": null,
          "type": "NS",
          "data": [
            "ns.gone.test."
          ]
        },
        {
          "id": "93a29cb46f04a4c5-0",
          "name": "ns",
          "ttl": null,
          "type": "A",
          "data": [
            "192.0.2.1"
          ]
        }
      ],
      "settings": false,
      "deletion": true
    }
  ],
  "more": false
};

export const zoneDefaults: ZoneDefaults = {
  "name_servers": [
    "ns1.example.net."
  ],
  "rname": "hostmaster.example.net.",
  "default_ttl": 3600,
  "refresh": 14400,
  "retry": 3600,
  "expire": 1209600,
  "minimum": 3600
};

export const namedConfig: NamedConfig = {
  "file": "/etc/bind/named.conf",
  "options": {
    "allow-query": [
      "any"
    ],
    "allow-recursion": [
      "none"
    ],
    "allow-transfer": [
      "key \"xfer\""
    ],
    "hostname": "none",
    "listen-on": {
      "port": 53,
      "addresses": [
        "127.0.0.1",
        "192.0.2.1"
      ]
    },
    "listen-on-v6": {
      "port": null,
      "addresses": [
        "none"
      ]
    },
    "querylog": null,
    "rate-limit": {
      "responses_per_second": 10,
      "log_only": true
    },
    "recursion": false,
    "server-id": "hostname",
    "version": "warn me"
  },
  "read_only": {},
  "warnings": [
    "/etc/bind/named.conf:8: option 'warn me' is deprecated"
  ],
  "closed_by_default": [
    "allow-transfer",
    "hostname",
    "version"
  ]
};

export const cluster: Cluster = {
  "cluster": true,
  "id": "a",
  "removed": true,
  "members": [
    {
      "id": "a",
      "name": "ns1",
      "url": "https://ns1:8443",
      "self": true
    },
    {
      "id": "b",
      "name": "ns2",
      "url": "https://ns2:8443",
      "last_contact": "2026-12-01T12:00:00Z",
      "problem": "no answer"
    }
  ],
  "waiting": [
    "example.test"
  ],
  "problems": {
    "other.test": "bindhole cannot share it"
  },
  "conflicts": [
    {
      "id": "1",
      "kind": "records",
      "zone": "example.test",
      "name": "www",
      "type": "A",
      "lost": {
        "data": [
          [
            "192.0.2.7"
          ]
        ],
        "ttl": null
      },
      "served": null,
      "server": "ns2",
      "time": "2026-12-01T12:00:00Z",
      "usable": true
    },
    {
      "id": "2",
      "kind": "option",
      "option": "recursion",
      "lost": true,
      "served": false,
      "server": "ns2",
      "time": "2026-12-01T12:00:00Z",
      "usable": false
    }
  ]
};

export const invite: { join: string; expires: string } = {
  "expires": "2026-12-01T12:00:00Z",
  "join": "bindhole-join:x"
};

export const queryLog: QueryLog = {
  "enabled": false,
  "queries": [
    {
      "time": "2026-12-01T12:00:00Z",
      "client": "127.0.0.1",
      "name": "7.8.9.10.in-addr.arpa",
      "type": "PTR",
      "flags": "-E(0)K"
    },
    {
      "time": "2026-12-01T12:00:00Z",
      "client": "127.0.0.2",
      "name": "lab.test",
      "type": "NS",
      "flags": "-"
    },
    {
      "time": "2026-12-01T12:00:00Z",
      "client": "127.0.0.2",
      "name": "lab.test",
      "type": "NS",
      "flags": "-"
    },
    {
      "time": "2026-12-01T12:00:00Z",
      "client": "127.0.0.1",
      "name": "new\\010line.lab.test",
      "type": "A",
      "flags": "-E(0)K"
    }
  ]
};

export const statisticsOff: Statistics = {
  "enabled": false,
  "history": [
    {
      "time": "2026-12-01T12:00:00Z",
      "queries": 3
    }
  ]
};

export const statistics: Statistics = {
  "enabled": true,
  "since": "2026-12-01T12:00:00Z",
  "queries": 9,
  "types": {
    "A": 9
  },
  "responses": {
    "NOERROR": 9
  },
  "zones": {
    "example.test": {
      "queries": 0,
      "nxdomain": 0,
      "types": {}
    },
    "other.test": {
      "queries": 9,
      "nxdomain": 1,
      "types": {
        "A": 9
      }
    }
  },
  "history": [
    {
      "time": "2026-12-01T12:00:00Z",
      "queries": 9
    }
  ]
};

export const info: Info = {
  "version": "v1.2.3",
  "named": {
    "reachable": true,
    "version": "BIND 9.18.49",
    "config_file": "",
    "zones": 103,
    "automatic_zones": 98,
    "last_reload": "done",
    "query_logging": false
  },
  "pending": "reload",
  "waiting": [
    "example.test"
  ]
};

export const infoUnreachable: Info = {
  "version": "v1.2.3",
  "named": {
    "reachable": false,
    "error": "rndc: connect failed"
  },
  "pending": "reload",
  "waiting": [
    "example.test"
  ]
};

export const refusal: { error: { key: string; message: string } } = {
  "error": {
    "key": "zone_not_found",
    "message": "There is no zone \"no.test\"."
  }
};

export const pendingChanges: {
  request: string;
  before: Info["pending"];
  after: Info["pending"];
}[] = [
  { request: "POST /zones", before: "", after: "reload" },
  { request: "POST /zones", before: "reload", after: "reload" },
  { request: "POST /zones", before: "reconfig", after: "reload" },
  { request: "DELETE /zones/d1.test", before: "", after: "reconfig" },
  { request: "DELETE /zones/d1.test", before: "reload", after: "reload" },
  { request: "DELETE /zones/d1.test", before: "reconfig", after: "reconfig" },
  { request: "POST /zones/example.test/records", before: "", after: "reload" },
  { request: "POST /zones/example.test/records", before: "reload", after: "reload" },
  { request: "POST /zones/example.test/records", before: "reconfig", after: "reload" },
  { request: "PUT /zones/example.test", before: "", after: "reload" },
  { request: "PUT /zones/example.test", before: "reload", after: "reload" },
  { request: "PUT /zones/example.test", before: "reconfig", after: "reload" },
  { request: "POST /zones/example.test/locks", before: "", after: "" },
  { request: "POST /zones/example.test/locks", before: "reload", after: "reload" },
  { request: "POST /zones/example.test/locks", before: "reconfig", after: "reconfig" },
  { request: "PUT /zone-defaults", before: "", after: "" },
  { request: "PUT /zone-defaults", before: "reload", after: "reload" },
  { request: "PUT /zone-defaults", before: "reconfig", after: "reconfig" },
  { request: "PUT /config/named", before: "", after: "reconfig" },
  { request: "PUT /config/named", before: "reload", after: "reload" },
  { request: "PUT /config/named", before: "reconfig", after: "reconfig" },
  { request: "PUT /statistics", before: "", after: "" },
  { request: "PUT /statistics", before: "reload", after: "reload" },
  { request: "PUT /statistics", before: "reconfig", after: "" },
  { request: "PUT /querylog", before: "", after: "" },
  { request: "PUT /querylog", before: "reload", after: "reload" },
  { request: "PUT /querylog", before: "reconfig", after: "reconfig" },
  { request: "POST /cluster/invite", before: "", after: "" },
  { request: "POST /cluster/invite", before: "reload", after: "reload" },
  { request: "POST /cluster/invite", before: "reconfig", after: "reconfig" },
  { request: "DELETE /cluster/members/b", before: "", after: "" },
  { request: "DELETE /cluster/members/b", before: "reload", after: "reload" },
  { request: "DELETE /cluster/members/b", before: "reconfig", after: "reconfig" },
  { request: "DELETE /cluster/conflicts/1", before: "", after: "" },
  { request: "DELETE /cluster/conflicts/1", before: "reload", after: "reload" },
  { request: "DELETE /cluster/conflicts/1", before: "reconfig", after: "reconfig" },
  { request: "POST /bind/reload", before: "", after: "" },
  { request: "POST /bind/reload", before: "reload", after: "" },
  { request: "POST /bind/reload", before: "reconfig", after: "" },
  { request: "POST /bind/reconfig", before: "", after: "" },
  { request: "POST /bind/reconfig", before: "reload", after: "reload" },
  { request: "POST /bind/reconfig", before: "reconfig", after: "" },
  { request: "POST /bind/restart", before: "", after: "" },
  { request: "POST /bind/restart", before: "reload", after: "" },
  { request: "POST /bind/restart", before: "reconfig", after: "" },
];
