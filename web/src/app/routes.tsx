import {
  Bot,
  Boxes,
  CloudDownload,
  KeyRound,
  LayoutDashboard,
  Lock,
  Recycle,
  ScrollText,
  Server,
  ShieldCheck,
  Timer,
  Users,
  Webhook,
  type LucideIcon,
} from "lucide-react";
import { lazy, type ComponentType, type LazyExoticComponent } from "react";

/** One route manifest for the sidebar and the router. */
export type RouteDef = {
  path: string;
  label?: string; // present → listed in the sidebar
  icon?: LucideIcon;
  group?: Group;
  admin?: boolean; // system administrators only
  element: LazyExoticComponent<ComponentType>;
  /** Other paths that light up this item (detail pages). */
  also?: string[];
  children?: { path: string; element: LazyExoticComponent<ComponentType> }[];
};

export const GROUPS = ["Registry", "Lifecycle", "Security", "Integrations", "Administration"] as const;
export type Group = (typeof GROUPS)[number];

export const ROUTES: RouteDef[] = [
  { path: "/", label: "Overview", icon: LayoutDashboard, group: "Registry", element: lazy(() => import("../pages/OverviewPage")) },
  {
    path: "/projects",
    label: "Projects",
    icon: Boxes,
    group: "Registry",
    also: ["/repositories"],
    element: lazy(() => import("../pages/ProjectsPage")),
    children: [
      { path: ":name", element: lazy(() => import("../pages/ProjectPage")) },
      { path: ":name/:tab", element: lazy(() => import("../pages/ProjectPage")) },
    ],
  },
  { path: "/retention", label: "Retention", icon: Timer, group: "Lifecycle", admin: true, element: lazy(() => import("../pages/RetentionPage")) },
  { path: "/gc", label: "Garbage collection", icon: Recycle, group: "Lifecycle", admin: true, element: lazy(() => import("../pages/GCPage")) },
  { path: "/immutability", label: "Tag immutability", icon: Lock, group: "Lifecycle", admin: true, element: lazy(() => import("../pages/ImmutablePage")) },
  { path: "/scanning", label: "Vulnerability scanning", icon: ShieldCheck, group: "Security", admin: true, element: lazy(() => import("../pages/ScanningPage")) },
  { path: "/sso", label: "Single sign-on", icon: KeyRound, group: "Security", admin: true, element: lazy(() => import("../pages/SSOPage")) },
  { path: "/proxy-caches", label: "Proxy caches", icon: CloudDownload, group: "Integrations", admin: true, element: lazy(() => import("../pages/ProxyCachesPage")) },
  { path: "/webhooks", label: "Webhooks", icon: Webhook, group: "Integrations", admin: true, element: lazy(() => import("../pages/WebhooksPage")) },
  { path: "/users", label: "Users", icon: Users, group: "Administration", admin: true, element: lazy(() => import("../pages/UsersPage")) },
  { path: "/robots", label: "Robot accounts", icon: Bot, group: "Administration", admin: true, element: lazy(() => import("../pages/RobotsPage")) },
  { path: "/audit", label: "Audit log", icon: ScrollText, group: "Administration", admin: true, element: lazy(() => import("../pages/AuditPage")) },
  { path: "/system", label: "System", icon: Server, group: "Administration", admin: true, element: lazy(() => import("../pages/SystemPage")) },
  { path: "/repositories/*", element: lazy(() => import("../pages/RepositoryPage")) },
  { path: "/account", element: lazy(() => import("../pages/AccountPage")) },
];

export const isActive = (r: RouteDef, pathname: string) =>
  r.path === "/" ? pathname === "/" : [r.path, ...(r.also ?? [])].some((p) => pathname === p || pathname.startsWith(p + "/"));
