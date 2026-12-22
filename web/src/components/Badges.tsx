import { Tooltip } from "antd";
import clsx from "clsx";
import type { Job, Scan } from "../lib/api";

/**
 * One token, one meaning:
 *   critical          solid danger
 *   high / failed     danger tint
 *   warning           warning tint
 *   running / info    info
 *   done / clean      success
 *   off / disabled    neutral outline
 */
type Tone = "critical" | "high" | "danger" | "warning" | "info" | "success" | "neutral";

export function Badge({ tone, text, outline = false, dot = true, className }: { tone: Tone; text: string; outline?: boolean; dot?: boolean; className?: string }) {
  return <span className={clsx("badge", `badge-${tone}`, outline && "badge-outline", !dot && "badge-plain", className)}>{text}</span>;
}

export function OnOffBadge({ on, onText = "On", offText = "Off" }: { on: boolean; onText?: string; offText?: string }) {
  return on ? <Badge tone="success" text={onText} /> : <Badge tone="neutral" text={offText} outline />;
}

export function JobStatusBadge({ job }: { job: Pick<Job, "status" | "dry_run"> }) {
  if (job.status === "running") return <Badge tone="info" text={job.dry_run ? "Dry run…" : "Running"} />;
  if (job.status === "failed") return <Badge tone="danger" text="Failed" />;
  return <Badge tone="success" text={job.dry_run ? "Dry run" : "Done"} outline />;
}

export function RoleBadge({ role }: { role: string }) {
  if (!role) return <span className="text-[13px] text-muted">—</span>;
  return <Badge tone={role === "admin" ? "info" : "neutral"} text={role[0].toUpperCase() + role.slice(1)} dot={false} outline={role !== "admin"} />;
}

export function SeverityBadge({ severity }: { severity: string }) {
  switch (severity) {
    case "CRITICAL":
      return <Badge tone="critical" text="Critical" />;
    case "HIGH":
      return <Badge tone="high" text="High" />;
    case "MEDIUM":
      return <Badge tone="warning" text="Medium" />;
    case "LOW":
      return <Badge tone="neutral" text="Low" outline />;
    default:
      return <Badge tone="neutral" text="Unknown" outline />;
  }
}

/** Latest scan of an image: counts per severity, or its state. */
export function ScanSummary({ scan }: { scan: Pick<Scan, "status" | "critical" | "high" | "medium" | "low"> | null }) {
  if (!scan) return <Badge tone="neutral" text="Not scanned" outline dot={false} />;
  if (scan.status === "pending") return <Badge tone="info" text="Queued" outline />;
  if (scan.status === "running") return <Badge tone="info" text="Scanning" />;
  if (scan.status === "failed") return <Badge tone="warning" text="Scan failed" />;
  const total = scan.critical + scan.high + scan.medium + scan.low;
  if (total === 0) return <Badge tone="success" text="No findings" outline />;
  const chips: [number, string, string][] = [
    [scan.critical, "sev-critical", "critical"],
    [scan.high, "sev-high", "high"],
    [scan.medium, "sev-medium", "medium"],
    [scan.low, "sev-low", "low"],
  ];
  return (
    <span className="inline-flex gap-0.5">
      {chips
        .filter(([n]) => n > 0)
        .map(([n, cls, label]) => (
          <Tooltip key={label} title={`${n} ${label}`}>
            <span className={clsx("sev-chip", cls)}>
              {n}
              {label[0].toUpperCase()}
            </span>
          </Tooltip>
        ))}
    </span>
  );
}
