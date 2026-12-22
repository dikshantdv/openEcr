export function bytes(n: number): string {
  if (!n) return "0 B";
  const u = ["B", "KiB", "MiB", "GiB", "TiB"];
  const i = Math.min(u.length - 1, Math.floor(Math.log(n) / Math.log(1024)));
  return (n / 1024 ** i).toFixed(i ? 1 : 0) + " " + u[i];
}

export function timeAgo(iso: string | null | undefined): string {
  if (!iso) return "Never";
  const s = (Date.now() - new Date(iso).getTime()) / 1000;
  if (s < 0) return timeUntil(iso);
  if (s < 45) return "just now";
  if (s < 3600) return `${Math.max(1, Math.round(s / 60))}m ago`;
  if (s < 86400) return `${Math.round(s / 3600)}h ago`;
  if (s < 86400 * 30) return `${Math.round(s / 86400)}d ago`;
  return new Date(iso).toLocaleDateString();
}

export function timeUntil(iso: string | null | undefined): string {
  if (!iso) return "—";
  const s = (new Date(iso).getTime() - Date.now()) / 1000;
  if (s <= 30) return "any moment";
  if (s < 3600) return `in ${Math.round(s / 60)}m`;
  if (s < 86400) return `in ${Math.round(s / 3600)}h`;
  return `in ${Math.round(s / 86400)}d`;
}

export const dateTime = (iso: string | null | undefined) => (iso ? new Date(iso).toLocaleString() : "");
export const shortDigest = (d: string) => d.replace("sha256:", "").slice(0, 12);
export const plural = (n: number, one: string, many = one + "s") => `${n} ${n === 1 ? one : many}`;
export const projectOf = (repo: string) => (repo.includes("/") ? repo.split("/")[0] : "library");

/** Human words for a duration string from the API ("1d", "2h", "30m"). */
export function durationWords(d: string): string {
  const m = d.match(/^(\d+)([dhms])$/);
  if (!m) return d;
  const n = Number(m[1]);
  const unit = { d: "day", h: "hour", m: "minute", s: "second" }[m[2] as "d" | "h" | "m" | "s"];
  return plural(n, unit);
}

/** "Every day", "Every 12 hours". */
export function everyWords(d: string): string {
  const w = durationWords(d);
  return w.startsWith("1 ") ? `Every ${w.slice(2)}` : `Every ${w}`;
}

/** "19 Dec 2026, 14:10" in the viewer's locale. */
export function shortDate(iso: string): string {
  return new Date(iso).toLocaleString(undefined, { dateStyle: "medium", timeStyle: "short" });
}
