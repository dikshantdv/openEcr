import clsx from "clsx";
import type { ReactNode } from "react";

/** KPI card: eyebrow, big grotesk number, caption; a brick bar on the one headline KPI. */
export function KpiCard({
  label,
  value,
  caption,
  headline = false,
  tone = "ink",
  onClick,
}: {
  label: string;
  value: ReactNode;
  caption?: ReactNode;
  headline?: boolean;
  tone?: "ink" | "danger" | "warning" | "success";
  onClick?: () => void;
}) {
  return (
    <div
      onClick={onClick}
      className={clsx(
        "relative bg-surface-1 border border-solid border-line rounded-card p-5 overflow-hidden transition-all duration-200",
        onClick && "cursor-pointer hover:-translate-y-px hover:border-navy/20 hover:shadow-card",
      )}
    >
      {headline && <span className="absolute left-0 top-0 bottom-0 w-0.5 bg-brick" />}
      <p className="eyebrow">{label}</p>
      <div
        className={clsx(
          "mt-2 font-grotesk text-[28px] font-semibold leading-none tnum",
          tone === "danger" ? "text-status-danger" : tone === "warning" ? "text-status-warning" : tone === "success" ? "text-status-success" : "text-ink",
        )}
      >
        {value}
      </div>
      {caption && <p className="text-xs text-muted mt-2">{caption}</p>}
    </div>
  );
}
