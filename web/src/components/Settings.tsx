import { Form, InputNumber, Select, Table, Tooltip } from "antd";
import { useState, type ReactNode } from "react";
import type { Job, Section as SectionName } from "../lib/api";
import { dateTime, timeAgo } from "../lib/format";
import { useResetSettings, useSaveSettings, useSettings } from "../lib/queries";
import { JobStatusBadge } from "./Badges";
import { EmptyState, Section, SettingsSource } from "./Bits";

const UNIT_SECONDS = { d: 86400, h: 3600, m: 60, s: 1 } as const;
type Unit = keyof typeof UNIT_SECONDS;
const UNIT_LABEL: Record<Unit, string> = { d: "days", h: "hours", m: "minutes", s: "seconds" };

/** Seconds in a duration string from the API: "7d", "1h30m", "90s". */
export function durationSeconds(d: string | undefined): number | null {
  if (!d) return null;
  const re = /(\d+(?:\.\d+)?)(d|h|m(?!s)|s)/g;
  let total = 0;
  let matched = "";
  for (const m of d.matchAll(re)) {
    total += parseFloat(m[1]) * UNIT_SECONDS[m[2] as Unit];
    matched += m[0];
  }
  return matched === d ? total : null;
}

/** A duration as a number and a unit; the value is a string like "6h". */
export function DurationInput({ value, onChange, units = ["d", "h", "m"], min = 0 }: { value?: string; onChange?: (v: string) => void; units?: Unit[]; min?: number }) {
  const secs = durationSeconds(value) ?? 0;
  const derived = units.find((u) => secs > 0 && secs % UNIT_SECONDS[u] === 0) ?? units[units.length - 1];
  const [chosen, setChosen] = useState<Unit>(derived);
  const unit = secs === 0 || secs % UNIT_SECONDS[chosen] === 0 ? chosen : derived;
  const n = Math.round(secs / UNIT_SECONDS[unit]);
  return (
    <span className="flex">
      <InputNumber min={min} value={n} onChange={(v) => onChange?.(`${v ?? 0}${unit}`)} className="flex-1" />
      <Select
        value={unit}
        style={{ width: 120 }}
        onChange={(u: Unit) => {
          setChosen(u);
          onChange?.(`${Math.max(min, Math.round(secs / UNIT_SECONDS[u])) || 1}${u}`);
        }}
        options={units.map((u) => ({ value: u, label: UNIT_LABEL[u] }))}
      />
    </span>
  );
}

/**
 * One settings section as a card: its rows, where the values come from, and a save button.
 * The form remounts when the saved values change so it always shows what's stored.
 */
export function SettingsForm<T extends object>({
  section,
  title,
  subtitle,
  initialValues,
  toBody = (v) => v,
  children,
  saveText = "Save",
  disabled,
  extraActions,
}: {
  section: SectionName;
  title: ReactNode;
  subtitle?: ReactNode;
  initialValues: T;
  toBody?: (v: T) => unknown;
  children: ReactNode;
  saveText?: string;
  disabled?: boolean;
  extraActions?: ReactNode;
}) {
  const settings = useSettings();
  const save = useSaveSettings(section);
  const reset = useResetSettings(section);
  const [form] = Form.useForm<T>();
  return (
    <Form<T> key={JSON.stringify(initialValues)} form={form} initialValues={initialValues} onFinish={(v) => save.mutate(toBody(v))} requiredMark={false} disabled={disabled}>
      <Section title={title} subtitle={subtitle} actions={<SettingsSource saved={settings.data?.saved[section]} onReset={() => reset.mutate()} resetting={reset.isPending} />}>
        {children}
        <div className="flex items-center justify-end gap-2 border-0 border-t border-solid border-line-hair bg-paper px-5 py-3">
          {extraActions}
          <button type="button" className="btn-sharp btn-ghost btn-sm" onClick={() => form.resetFields()} disabled={save.isPending}>
            Discard changes
          </button>
          <button type="submit" className="btn-sharp btn-brick btn-sm" disabled={save.isPending || disabled}>
            {save.isPending ? "Saving…" : saveText}
          </button>
        </div>
      </Section>
    </Form>
  );
}

/** Recent GC or retention runs. */
export function JobHistory({ jobs, loading, result }: { jobs?: Job[]; loading?: boolean; result: (j: Job) => ReactNode }) {
  return (
    <Section title="Recent runs" subtitle="Scheduled, manual and dry runs">
      <Table<Job>
        rowKey="id"
        size="middle"
        loading={loading}
        dataSource={jobs ?? []}
        pagination={{ pageSize: 10, hideOnSinglePage: true }}
        locale={{ emptyText: <EmptyState title="No runs yet" body="Runs show up here once one starts." /> }}
        columns={[
          {
            title: "Started",
            render: (_, j) => (
              <Tooltip title={dateTime(j.started_at)}>
                <span className="text-[13px] tnum">{timeAgo(j.started_at)}</span>
              </Tooltip>
            ),
          },
          { title: "Status", render: (_, j) => <JobStatusBadge job={j} /> },
          {
            title: "Took",
            render: (_, j) => (
              <span className="text-[13px] text-muted tnum">{j.finished_at ? took(new Date(j.finished_at).getTime() - new Date(j.started_at).getTime()) : "…"}</span>
            ),
          },
          { title: "Result", render: (_, j) => (j.error ? <span className="text-[13px] text-status-danger">{j.error}</span> : <span className="text-[13px]">{j.summary ? result(j) : "—"}</span>) },
        ]}
      />
    </Section>
  );
}

function took(ms: number) {
  if (ms < 1000) return `${ms}ms`;
  if (ms < 60_000) return `${(ms / 1000).toFixed(1)}s`;
  return `${Math.floor(ms / 60_000)}m ${Math.round((ms % 60_000) / 1000)}s`;
}
