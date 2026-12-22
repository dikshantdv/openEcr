// Thin client for the gateway's /api/v1 endpoints. The session lives in an HttpOnly cookie;
// state-changing requests also send the CSRF token the server handed out at login.

export class ApiError extends Error {
  constructor(public status: number, message: string) {
    super(message);
  }
}

let csrf = "";
export const setCSRF = (t: string) => (csrf = t);

export async function api<T = unknown>(method: string, path: string, body?: unknown): Promise<T> {
  const headers: Record<string, string> = {};
  if (body !== undefined) headers["Content-Type"] = "application/json";
  if (method !== "GET" && csrf) headers["X-CSRF-Token"] = csrf;
  const res = await fetch("/api/v1" + path, {
    method,
    headers,
    body: body === undefined ? undefined : JSON.stringify(body),
    credentials: "same-origin",
  });
  if (res.status === 204 || res.status === 202) return undefined as T;
  const text = await res.text();
  let data: any = undefined;
  try {
    data = text ? JSON.parse(text) : undefined;
  } catch {
    /* not JSON */
  }
  if (!res.ok) throw new ApiError(res.status, data?.error ?? res.statusText);
  return data as T;
}

export const get = <T>(path: string) => api<T>("GET", path);
export const errorText = (e: unknown) => (e instanceof Error ? e.message : String(e));
/** The temporary password typed at sign-in, kept in memory only so the forced change needn't ask again. */
let typedTemp = "";
export const rememberTempPassword = (p: string) => (typedTemp = p);
export const takeTempPassword = () => {
  const p = typedTemp;
  typedTemp = "";
  return p;
};

export const q = (params: Record<string, string>) => "?" + new URLSearchParams(params).toString();

// ---- types (mirror internal/store) ----

export interface User {
  id: number;
  username: string;
  email: string;
  is_admin: boolean;
  disabled: boolean;
  has_password: boolean;
  has_cli_secret: boolean;
  oidc: boolean;
  /** Signed in with a temporary password an administrator issued; must choose their own. */
  must_change_password: boolean;
  temp_password_until?: string;
  /** Role in every project, including ones created later ("" = none). */
  all_projects_role: string;
  /** Project name -> role; only in the admin users list. */
  projects?: Record<string, string>;
  created_at: string;
  last_login_at: string | null;
}

export interface Me {
  user: User;
  csrf: string;
  roles: Record<string, string>;
}

export interface AppConfig {
  oidc_enabled: boolean;
  oidc_label: string;
  registry_host: string;
  proxy_caches: string[] | null;
  gc_enabled: boolean;
  scan_on_push: boolean;
  version: string;
  webhook_events: string[];
}

export interface Project {
  id: number;
  name: string;
  kind: "local" | "proxy";
  proxy_cache: string;
  quota_bytes: number;
  block_severity: string;
  block_unscanned: boolean;
  require_signature: boolean;
  cosign_public_key: string;
  created_at: string;
  usage_bytes: number;
  role: string;
}

export interface Member {
  user_id: number;
  username: string;
  role: string;
}

export interface RepoSummary {
  name: string;
  tags: number;
  manifests: number;
  last_push: string;
}

export interface Vulnerability {
  id: string;
  package: string;
  installed: string;
  fixed: string;
  severity: string;
  title: string;
}

export interface Scan {
  digest: string;
  repository: string;
  status: string;
  critical: number;
  high: number;
  medium: number;
  low: number;
  unknown: number;
  report?: Vulnerability[];
  error?: string;
  finished_at: string | null;
}

export interface Tag {
  repository: string;
  tag: string;
  digest: string;
  media_type: string;
  size: number;
  pushed_at: string;
  last_pulled_at: string | null;
  immutable: boolean;
  scan: Scan | null;
}

export interface Permission {
  repo_pattern: string;
  actions: string[];
}

export interface Robot {
  id: number;
  name: string;
  description: string;
  disabled: boolean;
  created_at: string;
  last_used_at: string | null;
  permissions: Permission[];
}

export interface KeepRule {
  tag_regex: string;
  keep_last?: number;
  pushed_within?: string;
  pulled_within?: string;
}

export interface RetentionPolicy {
  id: number;
  name: string;
  repo_pattern: string;
  enabled: boolean;
  rules: KeepRule[];
  untagged_grace: string;
}

export interface RetentionItem {
  repository: string;
  action: "delete_tag" | "delete_manifest";
  tag?: string;
  digest: string;
  tags?: string[];
  reason: string;
  error?: string;
}

export interface ImmutableRule {
  id: number;
  repo_pattern: string;
  tag_regex: string;
  created_at: string;
}

export interface Job {
  id: number;
  kind: string;
  dry_run: boolean;
  status: string;
  started_at: string;
  finished_at: string | null;
  summary: any;
  report?: any;
  error?: string;
}

export interface Webhook {
  id: number;
  name: string;
  project: string;
  url: string;
  has_secret: boolean;
  events: string[];
  enabled: boolean;
  created_at: string;
}

export interface Delivery {
  id: number;
  event: string;
  payload: string;
  status: string;
  attempts: number;
  response_code: number;
  error: string;
  created_at: string;
  updated_at: string;
}

export interface AuditEntry {
  id: number;
  at: string;
  actor: string;
  action: string;
  resource: string;
  detail: string;
  addr: string;
}

// ---- settings (internal/settings, internal/api/settings.go) ----

export interface GCSettings {
  enabled: boolean;
  interval: string;
  safety_window: string;
  grace: string;
}

export interface RetentionSettings {
  enabled: boolean;
  interval: string;
}

export interface OIDCSettings {
  enabled: boolean;
  issuer: string;
  client_id: string;
  client_secret_set: boolean;
  admin_emails: string[];
  button_label: string;
  redirect_url: string;
}

export interface AuthSettings {
  session_ttl: string;
  token_ttl: string;
}

export interface ProxyCache {
  name: string;
  url: string;
  library: boolean;
  projects?: string[];
}

export interface Saved {
  updated_at: string;
  updated_by: string;
}

export type Section = "gc" | "retention" | "scanning" | "oidc" | "auth" | "proxy_caches";

export interface Settings {
  gc: GCSettings;
  retention: RetentionSettings;
  scanning: { scan_on_push: boolean };
  oidc: OIDCSettings;
  auth: AuthSettings;
  proxy_caches: ProxyCache[];
  saved: Partial<Record<Section, Saved>>;
  status: {
    gc_available: boolean;
    next_gc: string | null;
    next_retention: string | null;
    last_gc: Job | null;
    last_retention: Job | null;
    scanner_last_seen: string | null;
    scan_queue: number;
    scan_failed: number;
    unscanned: number;
    gc_pending: number;
  };
  system: {
    version: string;
    public_url: string;
    registry_host: string;
    upstream_url: string;
    db_path: string;
    registry_config: string;
    storage_driver: string;
    token_service: string;
  };
}

export interface Stats {
  repositories: number;
  tags: number;
  manifests: number;
  pulls_24h: number;
  pushes_24h: number;
  scan_critical: number;
  scan_high: number;
  scan_clean: number;
  unscanned: number;
  scan_queue: number;
  scan_failed: number;
  gc_pending: number;
  gc_pending_bytes: number;
}

export interface Overview {
  stats: Stats;
  jobs?: { gc?: Job; retention?: Job };
  recent_pushes?: AuditEntry[];
  health?: {
    gc_available: boolean;
    gc_scheduled: boolean;
    retention_scheduled: boolean;
    scan_on_push: boolean;
    scanner_last_seen: string | null;
    oidc: boolean;
    proxy_caches: number;
  };
}
