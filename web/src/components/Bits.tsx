import { App, Popconfirm, Tooltip } from "antd";
import clsx from "clsx";
import { Check, Copy } from "lucide-react";
import { useState, type ReactNode } from "react";
import type { Saved } from "../lib/api";
import { bytes, dateTime, timeAgo } from "../lib/format";

/** Empty states use the display face: calm, not an error. */
export function EmptyState({ title, body, action, icon }: { title: string; body?: ReactNode; action?: ReactNode; icon?: ReactNode }) {
  return (
    <div className="flex flex-col items-center justify-center px-6 py-14 text-center">
      {icon && <div className="mb-4 text-navy-200">{icon}</div>}
      <p className="font-display text-[26px] italic leading-tight text-ink">{title}</p>
      {body && <div className="mt-2 max-w-md text-[13px] text-muted">{body}</div>}
      {action && <div className="mt-5">{action}</div>}
    </div>
  );
}

export function CopyButton({ text, label = "Copy", ghost = false }: { text: string; label?: string; ghost?: boolean }) {
  const { message } = App.useApp();
  const [done, setDone] = useState(false);
  return (
    <button
      type="button"
      className={clsx("btn-sharp btn-sm", ghost ? "btn-ghost" : "btn-secondary")}
      onClick={async () => {
        await navigator.clipboard.writeText(text);
        setDone(true);
        message.success("Copied");
        setTimeout(() => setDone(false), 1500);
      }}
    >
      {done ? <Check size={14} /> : <Copy size={14} />}
      {label && (done ? "Copied" : label)}
    </button>
  );
}

export function CodeSlab({ code, copy = true, wrap = false }: { code: string; copy?: boolean; wrap?: boolean }) {
  return (
    <div>
      {copy && (
        <div className="flex justify-end bg-navy-800 px-2 py-1.5">
          <CopyButton text={code} />
        </div>
      )}
      <pre className="code-slab m-0" style={wrap ? { whiteSpace: "pre-wrap", wordBreak: "break-all" } : undefined}>
        {code}
      </pre>
    </div>
  );
}

/** A card with a header row: the page's building block. */
export function Section({
  title,
  subtitle,
  actions,
  children,
  className,
  bodyClassName,
}: {
  title: ReactNode;
  subtitle?: ReactNode;
  actions?: ReactNode;
  children: ReactNode;
  className?: string;
  bodyClassName?: string;
}) {
  return (
    <section className={clsx("surface-card", className)}>
      <div className="card-head">
        <div className="min-w-0">
          <h2 className="m-0 font-grotesk text-[15px] font-semibold text-ink">{title}</h2>
          {subtitle && <div className="m-0 mt-0.5 text-[12px] text-muted">{subtitle}</div>}
        </div>
        {actions && <div className="flex flex-shrink-0 flex-wrap items-center gap-2">{actions}</div>}
      </div>
      <div className={bodyClassName}>{children}</div>
    </section>
  );
}

/** Label/value rows for detail panels. */
export function Facts({ items }: { items: { label: string; value: ReactNode }[] }) {
  return (
    <dl className="m-0 grid grid-cols-[minmax(130px,max-content)_1fr] gap-x-6 gap-y-3 px-5 py-4 text-[13px]">
      {items.map((item) => (
        <div key={item.label} className="contents">
          <dt className="text-muted">{item.label}</dt>
          <dd className="m-0 min-w-0 break-words text-ink">{item.value}</dd>
        </div>
      ))}
    </dl>
  );
}

/** One setting: what it does on the left, the control on the right. */
export function SettingRow({ label, help, children }: { label: ReactNode; help?: ReactNode; children: ReactNode }) {
  return (
    <div className="setting-row">
      <div>
        <div className="setting-label">{label}</div>
        {help && <div className="setting-help">{help}</div>}
      </div>
      <div className="min-w-0">{children}</div>
    </div>
  );
}

/** Where a settings section's values come from, with a way back to the environment. */
export function SettingsSource({ saved, onReset, resetting }: { saved?: Saved; onReset: () => void; resetting?: boolean }) {
  if (!saved)
    return (
      <Tooltip title="Values come from the gateway's environment variables until you save here.">
        <span className="source-tag">
          <span className="badge badge-neutral badge-outline badge-plain">From environment</span>
        </span>
      </Tooltip>
    );
  return (
    <span className="source-tag">
      <Tooltip title={dateTime(saved.updated_at)}>
        <span>
          Saved by {saved.updated_by} · {timeAgo(saved.updated_at)}
        </span>
      </Tooltip>
      <Popconfirm title="Use the environment values again?" description="What you saved here is forgotten." okText="Reset" onConfirm={onReset}>
        <button type="button" className="btn-sharp btn-ghost btn-sm" disabled={resetting}>
          Reset
        </button>
      </Popconfirm>
    </span>
  );
}

export function QuotaBar({ used, quota }: { used: number; quota: number }) {
  if (!quota) return <span className="text-[13px] text-ink tnum">{bytes(used)}</span>;
  const pct = Math.min(100, (used / quota) * 100);
  return (
    <Tooltip title={`${bytes(used)} of ${bytes(quota)} (${pct.toFixed(0)}%)`}>
      <span className="inline-flex items-center gap-2.5">
        <span className="quota-track">
          <span className={clsx("quota-fill", pct > 90 && "hot")} style={{ width: `${pct}%` }} />
        </span>
        <span className="text-[12.5px] text-muted tnum">
          {bytes(used)} / {bytes(quota)}
        </span>
      </span>
    </Tooltip>
  );
}

export function Muted({ children }: { children: ReactNode }) {
  return <span className="text-muted">{children}</span>;
}

/** A secret shown once, with a copy button. */
export function OneTimeSecret({ value }: { value: string }) {
  return (
    <div className="border border-solid border-line bg-surface-2">
      <div className="flex items-center justify-between gap-3 px-3 py-2">
        <code className="min-w-0 break-all font-mono text-[12.5px] text-ink">{value}</code>
        <CopyButton text={value} />
      </div>
      <div className="border-0 border-t border-solid border-line-hair px-3 py-2 text-[12px] text-status-warning-fg">Shown once. Store it now; it can't be displayed again.</div>
    </div>
  );
}
