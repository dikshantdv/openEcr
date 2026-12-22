import { Drawer, Input, Popconfirm, Segmented, Table, Tooltip } from "antd";
import { Copy, Lock, RefreshCw, ScanSearch, Search, Tag as TagIcon, Trash2, Unlink } from "lucide-react";
import { useState } from "react";
import { useNavigate, useParams } from "react-router-dom";
import { Badge, ScanSummary, SeverityBadge } from "../components/Badges";
import { EmptyState } from "../components/Bits";
import { KpiCard } from "../components/KpiCard";
import { Page, PageHeader } from "../components/PageHeader";
import { api, q, type Scan, type Tag, type Vulnerability } from "../lib/api";
import { bytes, dateTime, projectOf, shortDigest, timeAgo } from "../lib/format";
import { tagsPath, useAct, useGet } from "../lib/queries";
import { useProjectRole, useSession } from "../lib/session";
import { App } from "antd";

const SEV_ORDER = ["CRITICAL", "HIGH", "MEDIUM", "LOW", "UNKNOWN"];

/** cosign attachments are stored as tags named after the image they belong to. */
const ATTACHMENT = /^sha256-([0-9a-f]{64})\.(sig|att|sbom)$/;
const attachmentKind = (tag: string) => ({ sig: "Signature", att: "Attestation", sbom: "SBOM" })[tag.match(ATTACHMENT)?.[2] as "sig" | "att" | "sbom"];

function ScanDrawer({ repo, tag, onClose }: { repo: string; tag: Tag | null; onClose: () => void }) {
  const scan = useGet<Scan>(["scan", tag?.digest], "/scans" + q({ repo, digest: tag?.digest ?? "" }), !!tag);
  const [filter, setFilter] = useState("");
  const [sev, setSev] = useState<string>("all");
  const s = scan.data;
  const rows = (s?.report ?? [])
    .filter((v) => (sev === "all" || v.severity === sev) && (!filter || (v.id + v.package + v.title).toLowerCase().includes(filter.toLowerCase())))
    .sort((a, b) => SEV_ORDER.indexOf(a.severity) - SEV_ORDER.indexOf(b.severity));
  return (
    <Drawer open={!!tag} onClose={onClose} width={960} title={tag ? `Vulnerabilities · ${repo}:${tag.tag}` : ""} destroyOnHidden>
      {s && (
        <>
          <div className="mb-5 grid grid-cols-2 gap-3 md:grid-cols-4">
            <KpiCard headline label="Critical" value={s.critical} tone={s.critical ? "danger" : "ink"} />
            <KpiCard label="High" value={s.high} tone={s.high ? "warning" : "ink"} />
            <KpiCard label="Medium" value={s.medium} />
            <KpiCard label="Low" value={s.low} />
          </div>
          <div className="mb-4 flex flex-col gap-3 md:flex-row md:items-center md:justify-between">
            <Segmented
              value={sev}
              onChange={(v) => setSev(String(v))}
              options={[
                { value: "all", label: "All" },
                { value: "CRITICAL", label: "Critical" },
                { value: "HIGH", label: "High" },
                { value: "MEDIUM", label: "Medium" },
                { value: "LOW", label: "Low" },
              ]}
            />
            <Input allowClear prefix={<Search size={14} className="text-muted" />} placeholder="CVE, package or title" value={filter} onChange={(e) => setFilter(e.target.value)} className="md:max-w-[280px]" />
          </div>
          {s.error && <p className="text-[13px] text-status-danger">{s.error}</p>}
          <div className="surface-card">
            <Table<Vulnerability>
              rowKey={(v) => v.id + v.package + v.installed}
              size="small"
              dataSource={rows}
              pagination={{ pageSize: 50, hideOnSinglePage: true }}
              locale={{ emptyText: <EmptyState title={s.status === "done" ? "No findings" : `Scan ${s.status}`} body={s.status === "done" ? "Trivy found nothing at this level." : undefined} /> }}
              columns={[
                { title: "Severity", render: (_, v) => <SeverityBadge severity={v.severity} />, width: 110 },
                { title: "ID", render: (_, v) => <span className="font-mono text-[12px]">{v.id}</span> },
                { title: "Package", dataIndex: "package" },
                { title: "Installed", render: (_, v) => <span className="font-mono text-[12px] text-muted">{v.installed}</span> },
                { title: "Fixed in", render: (_, v) => (v.fixed ? <span className="font-mono text-[12px] text-status-success-fg">{v.fixed}</span> : <span className="text-[12px] text-muted">No fix yet</span>) },
                { title: "Title", render: (_, v) => <span className="text-[12.5px]">{v.title}</span> },
              ]}
            />
          </div>
          <p className="mt-3 text-[12px] text-muted">Scanned {timeAgo(s.finished_at)} · {tag?.digest}</p>
        </>
      )}
    </Drawer>
  );
}

export default function RepositoryPage() {
  const repo = useParams()["*"] ?? "";
  const navigate = useNavigate();
  const { message } = App.useApp();
  const { config } = useSession();
  const project = projectOf(repo);
  const { canPush, canDelete } = useProjectRole(project);
  const key = ["tags", repo];
  const tags = useGet<Tag[]>(key, tagsPath(repo));
  const [report, setReport] = useState<Tag | null>(null);
  const [search, setSearch] = useState("");
  const rows = (tags.data ?? [])
    .filter((t) => t.tag.includes(search.trim()))
    .sort((a, b) => Number(ATTACHMENT.test(a.tag)) - Number(ATTACHMENT.test(b.tag)) || b.pushed_at.localeCompare(a.pushed_at));
  const scan = useAct((t: Tag) => api("POST", "/scans", { repo, digest: t.digest }), { ok: (_, t) => `Scan of ${t.tag} queued`, invalidate: [key] });
  const untag = useAct((t: Tag) => api("DELETE", "/repositories/tags" + q({ repo, tag: t.tag })), { ok: (_, t) => `Tag ${t.tag} removed`, invalidate: [key, ["stats"]] });
  const delImage = useAct((t: Tag) => api("DELETE", "/repositories/manifests" + q({ repo, digest: t.digest })), { ok: "Image deleted", invalidate: [key, ["stats"]] });

  const all = tags.data ?? [];
  const images = all.filter((t) => !ATTACHMENT.test(t.tag));
  const latest = images.reduce<Tag | null>((a, t) => (!a || t.pushed_at > a.pushed_at ? t : a), null);
  return (
    <Page>
      <PageHeader
        eyebrow={
          <span>
            <span className="cursor-pointer hover:text-ink" onClick={() => navigate("/projects")}>
              Projects
            </span>{" "}
            /{" "}
            <span className="cursor-pointer hover:text-ink" onClick={() => navigate(`/projects/${project}`)}>
              {project}
            </span>
          </span>
        }
        title={repo}
        subtitle={<span className="font-mono text-[12.5px]">{config.registry_host}/{repo}</span>}
        actions={
          <button className="btn-sharp btn-secondary" onClick={() => void tags.refetch()} disabled={tags.isFetching}>
            <RefreshCw size={14} className={tags.isFetching ? "animate-spin" : ""} /> Refresh
          </button>
        }
      />
      <div className="mb-6 grid grid-cols-1 gap-4 md:grid-cols-3">
        <KpiCard
          headline
          label="Tags"
          value={tags.isLoading ? "…" : images.length}
          caption={`${new Set(images.map((t) => t.digest)).size} distinct images${all.length > images.length ? ` · ${all.length - images.length} signatures and attachments` : ""}`}
        />
        <KpiCard label="Latest push" value={<span className="block truncate">{latest ? latest.tag : "—"}</span>} caption={latest ? timeAgo(latest.pushed_at) : "Nothing pushed"} />
        <KpiCard
          label="With critical findings"
          value={tags.isLoading ? "…" : images.filter((t) => t.scan?.critical).length}
          tone={images.some((t) => t.scan?.critical) ? "danger" : "ink"}
          caption={`${images.filter((t) => !t.scan).length} not scanned`}
        />
      </div>

      <div className="mb-4">
        <Input allowClear prefix={<Search size={14} className="text-muted" />} placeholder="Filter tags" value={search} onChange={(e) => setSearch(e.target.value)} className="sm:max-w-[320px]" />
      </div>
      <div className="surface-card">
        <Table<Tag>
          rowKey="tag"
          size="middle"
          loading={tags.isLoading}
          dataSource={rows}
          pagination={{ pageSize: 50, hideOnSinglePage: true }}
          scroll={{ x: "max-content" }}
          locale={{ emptyText: <EmptyState icon={<TagIcon size={30} />} title="No tags" body="Push an image to this repository and it appears here." /> }}
          columns={[
            {
              title: "Tag",
              render: (_, t) => (
                <span className="inline-flex items-center gap-2">
                  {attachmentKind(t.tag) ? (
                    <Tooltip title={t.tag}>
                      <span className="inline-flex items-center gap-2">
                        <Badge tone="info" text={attachmentKind(t.tag)!} outline dot={false} />
                        <span className="text-[12.5px] text-muted">for {shortDigest(t.tag.match(ATTACHMENT)![1])}</span>
                      </span>
                    </Tooltip>
                  ) : (
                    <span className="block max-w-[280px] truncate font-medium text-ink" title={t.tag}>
                      {t.tag}
                    </span>
                  )}
                  {t.immutable && (
                    <Tooltip title="Protected by an immutability rule: can't be overwritten or deleted">
                      <Lock size={13} className="text-navy-500" />
                    </Tooltip>
                  )}
                  {(t.media_type.includes("index") || t.media_type.includes("list")) && <Badge tone="info" text="Multi-arch" outline dot={false} />}
                </span>
              ),
            },
            {
              title: "Digest",
              render: (_, t) => (
                <Tooltip title={t.digest}>
                  <span className="code-pill">{shortDigest(t.digest)}</span>
                </Tooltip>
              ),
            },
            { title: "Size", align: "right", render: (_, t) => <span className="text-[13px] tnum">{t.size ? bytes(t.size) : "—"}</span> },
            {
              title: "Pushed",
              render: (_, t) => (
                <Tooltip title={dateTime(t.pushed_at)}>
                  <span className="text-[13px] text-muted tnum">{timeAgo(t.pushed_at)}</span>
                </Tooltip>
              ),
            },
            {
              title: "Last pulled",
              render: (_, t) => (
                <Tooltip title={dateTime(t.last_pulled_at)}>
                  <span className="text-[13px] text-muted tnum">{timeAgo(t.last_pulled_at)}</span>
                </Tooltip>
              ),
            },
            {
              title: "Vulnerabilities",
              render: (_, t) =>
                attachmentKind(t.tag) ? (
                  <span className="text-[12.5px] text-muted">—</span>
                ) : t.scan ? (
                  <span className="cursor-pointer" onClick={() => setReport(t)}>
                    <ScanSummary scan={t.scan} />
                  </span>
                ) : (
                  <ScanSummary scan={null} />
                ),
            },
            {
              title: "",
              align: "right",
              render: (_, t) => (
                <span className="inline-flex gap-1">
                  <Tooltip title="Copy pull command">
                    <button
                      className="btn-sharp btn-ghost btn-sm"
                      onClick={async () => {
                        await navigator.clipboard.writeText(`docker pull ${config.registry_host}/${repo}:${t.tag}`);
                        message.success("Pull command copied");
                      }}
                    >
                      <Copy size={14} />
                    </button>
                  </Tooltip>
                  {canPush && (
                    <Tooltip title="Scan again">
                      <button className="btn-sharp btn-ghost btn-sm" onClick={() => scan.mutate(t)}>
                        <ScanSearch size={14} />
                      </button>
                    </Tooltip>
                  )}
                  {canDelete && !t.immutable && (
                    <>
                      <Popconfirm title={`Remove tag ${t.tag}?`} description="The image stays if other tags use it." okText="Remove tag" onConfirm={() => untag.mutate(t)}>
                        <Tooltip title="Remove tag">
                          <button className="btn-sharp btn-ghost btn-sm">
                            <Unlink size={14} />
                          </button>
                        </Tooltip>
                      </Popconfirm>
                      <Popconfirm
                        title={`Delete image ${shortDigest(t.digest)}?`}
                        description="Every tag pointing at it goes too. Space is freed at the next garbage collection."
                        okText="Delete image"
                        okButtonProps={{ danger: true }}
                        onConfirm={() => delImage.mutate(t)}
                      >
                        <Tooltip title="Delete image">
                          <button className="btn-sharp btn-ghost btn-sm text-status-danger">
                            <Trash2 size={14} />
                          </button>
                        </Tooltip>
                      </Popconfirm>
                    </>
                  )}
                </span>
              ),
            },
          ]}
        />
      </div>
      <p className="mt-4 text-[12.5px] text-muted">Deleted tags and images free their space at the next garbage collection. Scans run in the background; refresh to see new results.</p>
      <ScanDrawer repo={repo} tag={report} onClose={() => setReport(null)} />
    </Page>
  );
}
