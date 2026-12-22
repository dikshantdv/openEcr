import { createContext, useContext } from "react";
import { higherRole } from "./roles";
import type { AppConfig, Me } from "./api";

export type SessionValue = { me: Me; config: AppConfig; signOut: () => Promise<void>; refreshMe: () => void };

export const SessionContext = createContext<SessionValue>(null!);
export const useSession = () => useContext(SessionContext);

/** The caller's role in a project: system admins act as project admins everywhere. */
export function useProjectRole(project: string) {
  const { me } = useSession();
  const role = me.user.is_admin ? "admin" : higherRole(me.roles?.[project], me.user.all_projects_role);
  return {
    role,
    canPull: role !== "",
    canPush: ["admin", "maintainer", "developer"].includes(role),
    canDelete: ["admin", "maintainer"].includes(role),
    canManage: role === "admin",
  };
}
