import { Table, Tooltip } from "antd";
import { ArrowRight, Boxes, CircleCheck, CircleDashed, CircleAlert } from "lucide-react";
import type { ReactNode } from "react";
import { useNavigate } from "react-router-dom";
import { JobStatusBadge } from "../components/Badges";
import { EmptyState, QuotaBar, Section } from "../components/Bits";
import { KpiCard } from "../components/KpiCard";
import { Page, PageHeader } from "../components/PageHeader";
import type { AuditEntry, Job } from "../lib/api";
import { bytes, dateTime, timeAgo } from "../lib/format";
import { useOverview, useProjects } from "../lib/queries";
import { useSession } from "../lib/session";

function HealthRow({ ok, warn, label, detail, to }: { ok: boolean; warn?: boolean; label: string; detail: ReactNode; to: string }) {
  const navigate = useNavigate();
  const Icon = ok ? CircleCheck : warn ? CircleAlert : CircleDashed;
  const color = ok ? "text-status-success" : warn ? "text-status-warning" : "text-muted";
  return (
    <li
      style={{ listStyle: "none" }}
      onClick={() => navigate(to)}
      className="group flex cursor-pointer items-center gap-3 border-0 border-b border-solid border-line-hair px-5 py-3 transition-colors last:border-b-0 hover:bg-surface-2"
    >
      <Icon size={17} className={color} strokeWidth={2} />
      <div className="min-w-0 flex-1">
        <div className="text-[13px] font-medium text-ink">{label}</div>
        <div className="text-[12px] text-muted">{detail}</div>
      </div>
      <ArrowRight size={14} className="text-line-soft transition-colors group-hover:text-ink" />
    </li>
  );
}

function jobLine(kind: "gc" | "retention", j?: Job) {
  if (!j) return "Never run";
  const s = j.summary ?? {};
  if (j.status === "failed") return `Failed ${timeAgo(j.started_at)}`;
  if (kind === "gc") return j.dry_run ? `Dry run ${timeAgo(j.started_at)}: ${s.candidates ?? 0} blobs deletable` : `${timeAgo(j.started_at)}: freed ${bytes(s.freed_bytes ?? 0)}`;
  return `${timeAgo(j.started_at)}: ${s.tags_deleted ?? 0} tags, ${s.manifests_deleted ?? 0} images deleted`;
}

export default function OverviewPage() {
  const { me } = useSession();
  const navigate = useNavigate();
  const overview = useOverview();
  const projects = useProjects();
  const st = overview.data?.stats;
  const h = overview.data?.health;
  const used = (projects.data ?? []).reduce((n, p) => n + p.usage_bytes, 0);
  const loading = overview.isLoading;
  const v = (n: number | undefined) => (loading ? "…" : (n ?? 0));

  return (
    <Page>
      <PageHeader
        eyebrow="Overview"
        title={`Hello, ${me.user.username}`}
        subtitle={me.user.is_admin ? "Everything stored in this registry, and how it is looked after." : "Images in the projects you belong to."}
        actions={
          <button className="btn-sharp btn-primary" onClick={() => navigate("/projects")}>
            <Boxes size={15} /> Projects
          </button>
        }
      />

      <div className="stagger mb-6 grid grid-cols-2 gap-4 lg:grid-cols-4">
        <KpiCard headline label="Repositories" value={v(st?.repositories)} caption={`${st?.tags ?? 0} tags · ${st?.manifests ?? 0} images`} onClick={() => navigate("/projects")} />
        <KpiCard label="Stored" value={projects.isLoading ? "…" : bytes(used)} caption={`Across ${projects.data?.length ?? 0} projects, layers counted once each`} />
        <KpiCard
          label="Critical findings"
          value={v(st?.scan_critical)}
          tone={st?.scan_critical ? "danger" : "ink"}
          caption={`${st?.scan_high ?? 0} more with high · ${st?.scan_clean ?? 0} clean · ${st?.unscanned ?? 0} not scanned`}
          onClick={me.user.is_admin ? () => navigate("/scanning") : undefined}
        />
        <KpiCard label="Last 24 hours" value={v(st?.pushes_24h)} caption={`images pushed · ${st?.pulls_24h ?? 0} tags pulled`} />
      </div>

      <div className="grid grid-cols-1 gap-6 xl:grid-cols-[minmax(0,1.6fr)_minmax(0,1fr)]">
        <Section title="Projects" subtitle="Storage against each project's quota" actions={<button className="btn-sharp btn-ghost btn-sm" onClick={() => navigate("/projects")}>All projects <ArrowRight size={13} /></button>}>
          <Table
            rowKey="id"
            size="middle"
            loading={projects.isLoading}
            dataSource={(projects.data ?? []).slice().sort((a, b) => b.usage_bytes - a.usage_bytes).slice(0, 8)}
            pagination={false}
            rowClassName="row-link"
            onRow={(p) => ({ onClick: () => navigate(`/projects/${p.name}`) })}
            locale={{ emptyText: <EmptyState icon={<Boxes size={30} />} title="No projects yet" body={me.user.is_admin ? "Create a project to start pushing images." : "Ask an administrator to add you to a project."} /> }}
            columns={[
              { title: "Project", render: (_, p) => <span className="font-medium text-ink">{p.name}</span> },
              { title: "Type", render: (_, p) => <span className="text-[13px] text-muted">{p.kind === "proxy" ? `Cache of ${p.proxy_cache}` : "Private"}</span> },
              { title: "Storage", render: (_, p) => (p.kind === "proxy" ? <span className="text-[13px] text-muted">—</span> : <QuotaBar used={p.usage_bytes} quota={p.quota_bytes} />) },
            ]}
          />
        </Section>

        {me.user.is_admin && h && (
          <Section title="Upkeep" subtitle="What runs in the background">
            <ul className="m-0 p-0">
              <HealthRow
                ok={h.gc_available && h.gc_scheduled}
                warn={!h.gc_available}
                label="Garbage collection"
                detail={!h.gc_available ? "Not available: the gateway can't reach Distribution's storage" : h.gc_scheduled ? jobLine("gc", overview.data?.jobs?.gc) : "Not scheduled · " + jobLine("gc", overview.data?.jobs?.gc)}
                to="/gc"
              />
              <HealthRow ok={h.retention_scheduled} label="Retention" detail={h.retention_scheduled ? jobLine("retention", overview.data?.jobs?.retention) : "Not scheduled · nothing is deleted automatically"} to="/retention" />
              <HealthRow
                ok={h.scan_on_push && !!h.scanner_last_seen}
                warn={h.scan_on_push && !h.scanner_last_seen}
                label="Vulnerability scanning"
                detail={
                  !h.scan_on_push
                    ? "Scan on push is off"
                    : h.scanner_last_seen
                      ? `Scanner seen ${timeAgo(h.scanner_last_seen)} · ${st?.scan_queue ?? 0} queued`
                      : "No scanner has connected since the gateway started"
                }
                to="/scanning"
              />
              <HealthRow ok={h.oidc} label="Single sign-on" detail={h.oidc ? "On" : "Off · people sign in with passwords"} to="/sso" />
              <HealthRow ok={h.proxy_caches > 0} label="Proxy caches" detail={h.proxy_caches ? `${h.proxy_caches} upstream${h.proxy_caches > 1 ? "s" : ""} configured` : "None configured"} to="/proxy-caches" />
            </ul>
          </Section>
        )}
      </div>

      {me.user.is_admin && (
        <Section
          className="mt-6"
          title="Recent pushes"
          actions={<button className="btn-sharp btn-ghost btn-sm" onClick={() => navigate("/audit")}>Audit log <ArrowRight size={13} /></button>}
        >
          <Table<AuditEntry>
            rowKey="id"
            size="middle"
            loading={loading}
            dataSource={overview.data?.recent_pushes ?? []}
            pagination={false}
            rowClassName="row-link"
            onRow={(e) => ({ onClick: () => navigate(`/repositories/${e.resource.split(/[:@]/)[0]}`) })}
            locale={{ emptyText: <EmptyState title="Nothing pushed yet" body="Pushes show up here as they happen." /> }}
            columns={[
              { title: "Image", render: (_, e) => <span className="font-mono text-[12.5px] text-ink">{e.resource}</span> },
              { title: "By", render: (_, e) => <span className="text-[13px]">{e.actor}</span> },
              {
                title: "When",
                render: (_, e) => (
                  <Tooltip title={dateTime(e.at)}>
                    <span className="text-[13px] text-muted tnum">{timeAgo(e.at)}</span>
                  </Tooltip>
                ),
              },
            ]}
          />
        </Section>
      )}
      {me.user.is_admin && overview.data?.jobs?.gc?.status === "running" && (
        <p className="mt-4 text-[12px] text-muted">
          <JobStatusBadge job={overview.data.jobs.gc} /> Garbage collection is running; the registry stays online.
        </p>
      )}
    </Page>
  );
}
