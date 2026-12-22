import { useQueryClient } from "@tanstack/react-query";
import { Alert, Form, Popconfirm, Switch } from "antd";
import { DatabaseZap, Play, Recycle, ScanEye } from "lucide-react";
import { useState } from "react";
import { EmptyState, Facts, Section, SettingRow } from "../components/Bits";
import { KpiCard } from "../components/KpiCard";
import { Page, PageHeader } from "../components/PageHeader";
import { DurationInput, durationSeconds, JobHistory, SettingsForm } from "../components/Settings";
import { api, type GCSettings } from "../lib/api";
import { bytes, durationWords, everyWords, timeAgo, timeUntil } from "../lib/format";
import { useAct, useJobs, useSettings } from "../lib/queries";

type DryResult = { candidates: number; candidate_bytes: number; live_blobs: number; manifests: number; repositories: number; too_young: number };

const minutes = (min: number) => (_: unknown, v: string) => ((durationSeconds(v) ?? 0) >= min * 60 ? Promise.resolve() : Promise.reject(new Error(`At least ${min} minutes`)));

export default function GCPage() {
  const client = useQueryClient();
  const settings = useSettings();
  const s = settings.data;
  const running = useJobs("gc").data?.some((j) => j.status === "running") ?? false;
  const jobs = useJobs("gc", running);
  const [dry, setDry] = useState<DryResult | null>(null);
  const [reconciled, setReconciled] = useState<string | null>(null);

  const dryRun = useAct(() => api<{ result: DryResult }>("POST", "/gc/run", { dry_run: true }), { invalidate: [["jobs", "gc"]], onDone: (r) => setDry(r.result) });
  const runNow = useAct(() => api("POST", "/gc/run", { dry_run: false }), {
    ok: "Garbage collection started. The registry stays online.",
    onDone: () => setTimeout(() => void client.invalidateQueries({ queryKey: ["jobs", "gc"] }), 800),
  });
  const reconcile = useAct(() => api<{ repositories: number; added: number; removed: number; dropped_repositories: number }>("POST", "/reconcile"), {
    onDone: (r) => setReconciled(`Checked ${r.repositories} repositories: ${r.added} images added, ${r.removed} removed, ${r.dropped_repositories} empty repositories dropped.`),
    invalidate: [["stats"]],
  });

  if (s && !s.status.gc_available)
    return (
      <Page>
        <PageHeader title="Garbage collection" subtitle="Frees the storage used by deleted images." />
        <Section title="Not available yet" subtitle="The gateway needs to see Distribution's storage to collect it">
          <div className="p-6">
            <ol className="steps">
              <li>
                Set <code className="code-pill">GW_REGISTRY_CONFIG</code> on the gateway to the path of Distribution's <code className="code-pill">config.yml</code>.
              </li>
              <li>Give the gateway the same storage: mount the registry's data volume (filesystem), or the same S3/R2 credentials the config uses.</li>
              <li>Restart the gateway. Schedule and safety settings then appear on this page.</li>
            </ol>
          </div>
        </Section>
      </Page>
    );

  const last = s?.status.last_gc;
  const g = s?.gc;
  return (
    <Page>
      <PageHeader
        title="Garbage collection"
        subtitle="Deletes layers no image uses any more. Runs while the registry stays online."
        actions={
          <>
            <button className="btn-sharp btn-secondary" onClick={() => dryRun.mutate()} disabled={dryRun.isPending || running}>
              <ScanEye size={15} /> {dryRun.isPending ? "Checking…" : "Dry run"}
            </button>
            <Popconfirm
              title="Collect garbage now?"
              description={`Unused blobs older than ${g ? durationWords(g.safety_window) : "the safety window"} are deleted after a ${g ? durationWords(g.grace) : "short"} grace period.`}
              okText="Run now"
              onConfirm={() => runNow.mutate()}
            >
              <button className="btn-sharp btn-brick" disabled={runNow.isPending || running}>
                <Play size={15} /> {running ? "Running…" : "Run now"}
              </button>
            </Popconfirm>
          </>
        }
      />

      <div className="mb-6 grid grid-cols-2 gap-4 lg:grid-cols-4">
        <KpiCard
          headline
          label="Last run"
          value={last ? (last.dry_run ? "Dry run" : bytes(last.summary?.freed_bytes ?? 0)) : "Never"}
          caption={last ? `${last.dry_run ? `${last.summary?.candidates ?? 0} blobs could go` : "freed"} · ${timeAgo(last.started_at)}` : "No run yet"}
        />
        <KpiCard label="Next scheduled run" value={g?.enabled ? timeUntil(s?.status.next_gc) : "Off"} caption={g?.enabled ? everyWords(g.interval) : "Only when you press Run now"} />
        <KpiCard label="Hidden right now" value={s?.status.gc_pending ?? "…"} caption="Blobs marked by a run in progress" tone={s?.status.gc_pending ? "warning" : "ink"} />
        <KpiCard label="Safety window" value={g ? durationWords(g.safety_window) : "…"} caption="Newer blobs are never touched" />
      </div>

      {dry && (
        <Alert
          className="mb-6"
          type="info"
          showIcon
          closable
          onClose={() => setDry(null)}
          message={`Dry run: ${dry.candidates} unused blobs (${bytes(dry.candidate_bytes)}) can be deleted`}
          description={`${dry.live_blobs} blobs are in use by ${dry.manifests} images in ${dry.repositories} repositories. ${dry.too_young} unused blobs are newer than the safety window and stay.`}
        />
      )}

      <div className="grid grid-cols-1 gap-6 xl:grid-cols-[minmax(0,1.4fr)_minmax(0,1fr)]">
        {g && (
          <SettingsForm<GCSettings> section="gc" title="Schedule and safety" subtitle="Changes apply at once, no restart needed" initialValues={g}>
            <SettingRow label="Run on a schedule" help="Off means garbage collection only runs when you press Run now.">
              <Form.Item name="enabled" valuePropName="checked" noStyle>
                <Switch />
              </Form.Item>
            </SettingRow>
            <SettingRow label="How often" help="Time between scheduled runs, counted from the last one. Daily suits most registries.">
              <Form.Item name="interval" rules={[{ validator: minutes(10) }]} className="mb-0">
                <DurationInput />
              </Form.Item>
            </SettingRow>
            <SettingRow
              label="Safety window"
              help="Blobs uploaded more recently than this are never collected, so a push that is still uploading layers can't lose them. Keep it longer than your slowest push."
            >
              <Form.Item name="safety_window" rules={[{ validator: minutes(10) }]} className="mb-0">
                <DurationInput />
              </Form.Item>
            </SettingRow>
            <SettingRow label="Grace period" help="After unused blobs are hidden, the run waits this long and checks again before deleting. A client that pushes a hidden blob again in this time keeps it.">
              <Form.Item name="grace" className="mb-0">
                <DurationInput units={["m", "s"]} />
              </Form.Item>
            </SettingRow>
          </SettingsForm>
        )}

        <Section title="How a run works" subtitle="No read-only mode, no downtime">
          <div className="p-5">
            <ol className="steps">
              <li>Mark every blob that a tagged or untagged image still uses.</li>
              <li>Pick unused blobs older than the safety window and hide them: pulls get "not found", pushes upload them again.</li>
              <li>Wait the grace period, then mark again. Anything used in between is kept.</li>
              <li>Delete what is still unused and free the space.</li>
            </ol>
          </div>
          <div className="border-0 border-t border-solid border-line-hair">
            <Facts
              items={[
                { label: "Metadata", value: <span className="text-muted">If image lists ever disagree with storage, reconcile rebuilds them from Distribution.</span> },
              ]}
            />
            <div className="px-5 pb-5">
              <button className="btn-sharp btn-secondary btn-sm" onClick={() => reconcile.mutate()} disabled={reconcile.isPending}>
                <DatabaseZap size={14} /> {reconcile.isPending ? "Reconciling…" : "Reconcile metadata"}
              </button>
              {reconciled && <p className="mb-0 mt-3 text-[12.5px] text-muted">{reconciled}</p>}
            </div>
          </div>
        </Section>
      </div>

      <div className="mt-6">
        <JobHistory
          jobs={jobs.data}
          loading={jobs.isLoading}
          result={(j) =>
            j.dry_run
              ? `${j.summary.candidates} blobs could be deleted (${bytes(j.summary.candidate_bytes)})`
              : `${j.summary.deleted ?? 0} blobs deleted, ${bytes(j.summary.freed_bytes ?? 0)} freed${j.summary.rescued ? ` · ${j.summary.rescued} rescued by new pushes` : ""}`
          }
        />
      </div>
      {!s && settings.isLoading && <EmptyState title="Loading…" icon={<Recycle size={28} />} />}
    </Page>
  );
}
