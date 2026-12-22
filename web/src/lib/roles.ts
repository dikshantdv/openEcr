/** Project roles, mirrored from the gateway's RBAC. */
export const ROLES = [
  { value: "admin", label: "Admin", help: "Pull, push, delete; manages members and policies" },
  { value: "maintainer", label: "Maintainer", help: "Pull, push and delete" },
  { value: "developer", label: "Developer", help: "Pull and push" },
  { value: "guest", label: "Guest", help: "Pull only" },
];

const RANK: Record<string, number> = { guest: 1, developer: 2, maintainer: 3, admin: 4 };

/** Whichever of two roles grants more, as the gateway decides it. */
export const higherRole = (a = "", b = "") => ((RANK[b] ?? 0) > (RANK[a] ?? 0) ? b : a);

/** What the Users page edits: a role in every project plus specific project roles. */
export type Access = { all_projects: string; projects: Record<string, string> };

export const roleLabel = (r: string) => ROLES.find((x) => x.value === r)?.label ?? r;
