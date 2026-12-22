import type { ReactNode } from "react";

/** Page header : title and one muted line on the left, the screen's actions on the right. */
export function PageHeader({ title, subtitle, actions, eyebrow, children }: { title: ReactNode; subtitle?: ReactNode; actions?: ReactNode; eyebrow?: ReactNode; children?: ReactNode }) {
  return (
    <div className="border-solid border-0 border-b border-line pb-5 mb-6">
      <div className="flex flex-col gap-3 md:flex-row md:items-center md:justify-between">
        <div className="min-w-0">
          {eyebrow && <div className="eyebrow mb-1.5">{eyebrow}</div>}
          <h1 className="font-grotesk text-[22px] font-semibold text-ink leading-tight">{title}</h1>
          {subtitle && <div className="text-[13px] text-muted mt-1">{subtitle}</div>}
        </div>
        {actions && <div className="flex flex-wrap items-center gap-2 flex-shrink-0">{actions}</div>}
      </div>
      {children}
    </div>
  );
}

/** The standard page body: content padding on the canvas, capped for very wide screens. */
export function Page({ children }: { children: ReactNode }) {
  return <div className="anim-page mx-auto max-w-[1400px] px-4 py-6 lg:px-8">{children}</div>;
}
