// The record types of the engine, written by make web-answers. Do not edit.

export const engineRecordTypes: Record<
  string,
  { fields: number; repeats: boolean }
> = {
  A: { fields: 1, repeats: false },
  AAAA: { fields: 1, repeats: false },
  CAA: { fields: 3, repeats: false },
  CNAME: { fields: 1, repeats: false },
  DS: { fields: 4, repeats: false },
  HTTPS: { fields: 3, repeats: true },
  MX: { fields: 2, repeats: false },
  NAPTR: { fields: 6, repeats: false },
  NS: { fields: 1, repeats: false },
  PTR: { fields: 1, repeats: false },
  SRV: { fields: 4, repeats: false },
  SSHFP: { fields: 3, repeats: false },
  SVCB: { fields: 3, repeats: true },
  TLSA: { fields: 4, repeats: false },
  TXT: { fields: 1, repeats: true },
};
