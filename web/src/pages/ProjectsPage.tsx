import { Drawer, Form, Input, InputNumber, Segmented, Select, Table, Tooltip } from "antd";
import { Boxes, CloudDownload, Plus, Search } from "lucide-react";
import { useState } from "react";
import { useNavigate } from "react-router-dom";
import { Badge, RoleBadge } from "../components/Badges";
import { EmptyState, QuotaBar } from "../components/Bits";
import { KpiCard } from "../components/KpiCard";
import { Page, PageHeader } from "../components/PageHeader";
import { api, type Project } from "../lib/api";
import { bytes } from "../lib/format";
import { useAct, useProjects } from "../lib/queries";
import { useSession } from "../lib/session";

type NewProject = { name: string; kind: "local" | "proxy"; proxy_cache?: string; quota_gib?: number };

function NewProjectDrawer({ open, onClose }: { open: boolean; onClose: () => void }) {
  const { config } = useSession();
  const navigate = useNavigate();
  const [form] = Form.useForm<NewProject>();
  const kind = Form.useWatch("kind", form) ?? "local";
  const caches = config.proxy_caches ?? [];
  const create = useAct(
    (v: NewProject) =>
      api("POST", "/projects", { name: v.name, kind: v.kind, proxy_cache: v.kind === "proxy" ? v.proxy_cache : "", quota_bytes: v.quota_gib ? Math.round(v.quota_gib * 1024 ** 3) : 0 }),
    { ok: "Project created", invalidate: [["projects"], ["me"]], onDone: (_, v) => (onClose(), navigate(`/projects/${v.name}`)) },
  );
  return (
    <Drawer
      open={open}
      onClose={onClose}
      width={520}
      title="New project"
      destroyOnHidden
      footer={
        <div className="drawer-footer">
          <button className="btn-sharp btn-secondary" onClick={onClose}>
            Cancel
          </button>
          <button className="btn-sharp btn-brick" onClick={() => form.submit()} disabled={create.isPending}>
            {create.isPending ? "Creating…" : "Create project"}
          </button>
        </div>
      }
    >
      <Form<NewProject> form={form} layout="vertical" requiredMark={false} initialValues={{ kind: "local", proxy_cache: caches[0] }} onFinish={(v) => create.mutate(v)}>
        <Form.Item name="kind" label="Type">
          <Segmented
            block
            options={[
              { value: "local", label: "Private images" },
              { value: "proxy", label: "Pull-through cache", disabled: caches.length === 0 },
            ]}
          />
        </Form.Item>
        {caches.length === 0 && <p className="-mt-3 mb-5 text-[12px] text-muted">Add an upstream under Proxy caches to mirror Docker Hub or another registry.</p>}
        <Form.Item
          name="name"
          label="Name"
          normalize={(v: string) => v?.toLowerCase()}
          rules={[
            { required: true, message: "Name the project" },
            { pattern: /^[a-z0-9]+(?:[._-][a-z0-9]+)*$/, message: "Lowercase letters, digits and . _ -" },
          ]}
          extra={`Images are pushed as ${config.registry_host}/<name>/<image>:<tag>.`}
        >
          <Input placeholder={kind === "proxy" ? "hub" : "apps"} autoFocus />
        </Form.Item>
        {kind === "proxy" ? (
          <Form.Item name="proxy_cache" label="Upstream" rules={[{ required: true, message: "Choose an upstream" }]} extra="Pulls of <name>/redis:7 fetch redis:7 from this upstream once, then serve it from the cache.">
            <Select options={caches.map((c) => ({ value: c, label: c }))} />
          </Form.Item>
        ) : (
          <Form.Item name="quota_gib" label="Storage quota (GiB)" extra="Pushes that would go over it are refused. Leave empty for no limit.">
            <InputNumber min={0} step={1} className="w-full" placeholder="Unlimited" />
          </Form.Item>
        )}
      </Form>
    </Drawer>
  );
}

export default function ProjectsPage() {
  const { me } = useSession();
  const navigate = useNavigate();
  const projects = useProjects();
  const [creating, setCreating] = useState(false);
  const [search, setSearch] = useState("");
  const all = projects.data ?? [];
  const rows = all.filter((p) => p.name.includes(search.trim().toLowerCase()));
  const local = all.filter((p) => p.kind === "local");

  return (
    <Page>
      <PageHeader
        title="Projects"
        subtitle="A project is the first part of an image name. Members, quotas and pull policies are set per project."
        actions={
          me.user.is_admin && (
            <button className="btn-sharp btn-brick" onClick={() => setCreating(true)}>
              <Plus size={15} /> New project
            </button>
          )
        }
      />
      <div className="mb-6 grid grid-cols-1 gap-4 md:grid-cols-3">
        <KpiCard headline label="Projects" value={projects.isLoading ? "…" : all.length} caption={`${local.length} private · ${all.length - local.length} caches`} />
        <KpiCard label="Stored" value={projects.isLoading ? "…" : bytes(local.reduce((n, p) => n + p.usage_bytes, 0))} caption="In private projects" />
        <KpiCard label="With pull policies" value={projects.isLoading ? "…" : all.filter((p) => p.block_severity || p.block_unscanned || p.require_signature).length} caption="Block vulnerable, unscanned or unsigned images" />
      </div>

      <div className="mb-4 flex flex-col gap-3 sm:flex-row sm:items-center sm:justify-between">
        <Input allowClear prefix={<Search size={14} className="text-muted" />} placeholder="Search projects" value={search} onChange={(e) => setSearch(e.target.value)} className="sm:max-w-[320px]" />
      </div>

      <div className="surface-card">
        <Table<Project>
          rowKey="id"
          size="middle"
          loading={projects.isLoading}
          dataSource={rows}
          pagination={{ pageSize: 50, hideOnSinglePage: true }}
          scroll={{ x: "max-content" }}
          rowClassName="row-link"
          onRow={(p) => ({ onClick: () => navigate(`/projects/${p.name}`) })}
          locale={{
            emptyText: (
              <EmptyState
                icon={<Boxes size={32} />}
                title={all.length ? "Nothing matches" : "No projects yet"}
                body={all.length ? "Try another name." : me.user.is_admin ? "Create a project to start pushing images." : "Ask an administrator to add you to a project."}
              />
            ),
          }}
          columns={[
            {
              title: "Name",
              render: (_, p) => (
                <span className="inline-flex items-center gap-2.5">
                  <span className="flex h-7 w-7 items-center justify-center bg-surface-2 text-navy-500">{p.kind === "proxy" ? <CloudDownload size={14} /> : <Boxes size={14} />}</span>
                  <span className="font-medium text-ink">{p.name}</span>
                </span>
              ),
            },
            { title: "Type", render: (_, p) => (p.kind === "proxy" ? <Badge tone="info" text={`Cache · ${p.proxy_cache}`} outline /> : <span className="text-[13px] text-muted">Private</span>) },
            { title: "Storage", render: (_, p) => (p.kind === "proxy" ? <span className="text-muted">—</span> : <QuotaBar used={p.usage_bytes} quota={p.quota_bytes} />) },
            {
              title: "Pull policies",
              render: (_, p) => {
                const tags = [
                  p.block_severity && <Badge key="s" tone="warning" text={`Blocks ${p.block_severity.toLowerCase()}+`} outline />,
                  p.block_unscanned && <Badge key="u" tone="neutral" text="Scan required" outline />,
                  p.require_signature && <Badge key="g" tone="info" text="Signed only" outline />,
                ].filter(Boolean);
                return tags.length ? <span className="inline-flex flex-wrap gap-1">{tags}</span> : <span className="text-[13px] text-muted">None</span>;
              },
            },
            {
              title: "Your role",
              render: (_, p) => (
                <Tooltip title={me.user.is_admin && !me.roles?.[p.name] ? "System administrators manage every project" : undefined}>
                  <span>
                    <RoleBadge role={p.role} />
                  </span>
                </Tooltip>
              ),
            },
          ]}
        />
      </div>
      <NewProjectDrawer open={creating} onClose={() => setCreating(false)} />
    </Page>
  );
}
