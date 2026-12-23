import type { Answer } from "../api/types";

/** What an answer of named means, in words. */
export function summary(answer: Answer): string {
  switch (answer.status) {
    case "NOERROR":
      if (answer.records.length > 0) return "named answers:";
      if (!answer.authoritative) {
        return "Another name server answers for this name:";
      }
      return "The name exists, but it has no record of this type.";
    case "NXDOMAIN":
      return "The name does not exist.";
    case "REFUSED":
      return "named refuses to answer this server. See “Answer queries from”.";
    default:
      return `named answers ${answer.status}.`;
  }
}
