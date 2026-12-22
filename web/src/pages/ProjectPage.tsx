import { AutoComplete, Form, Input, InputNumber, Popconfirm, Select, Switch, Table, Tabs, Tooltip } from "antd";
import { Boxes, Trash2, UserPlus } from "lucide-react";
import { useState } from "react";
import { useNavigate, useParams } from "react-router-dom";
import { Badge, RoleBadge } from "../components/Badges";
import { CodeSlab, EmptyState, Facts, QuotaBar, Section, SettingRow } from "../components/Bits";
import { Page, PageHeader } from "../components/PageHeader";
import { api, type Member, type Project, type RepoSummary, type User } from "../lib/api";
import { dateTime, timeAgo } from "../lib/format";
import { useAct, useGet } from "../lib/queries";
import { ROLES } from "../lib/roles";
import { useProjectRole, useSession } from "../lib/session";


function Repositories({ project }: { project: Project }) {
  const { config } = useSession();
  const navigate = useNavigate();
  const repos = useGet<RepoSummary[]>(["repos", project.name], `/projects/${project.name}/repositories`, project.kind === "local");
  const host = config.registry_host;
  if (project.kind === "proxy")
    return (
      <Section title="Pull through this cache" subtitle={`Mirrors ${project.proxy_cache}. Images are fetched on first pull and kept in the cache's own storage.`}>
        <div className="p-5">
          <CodeSlab code={`docker pull ${host}/${project.name}/redis:7\ndocker pull ${host}/${project.name}/bitnami/postgresql:16`} />
          <p className="mb-0 mt-4 text-[13px] text-muted">Cached images don't appear in this list, and the project is read-only: pushes are refused.</p>
        </div>
      </Section>
    );
  return (
    <div className="surface-card">
      <Table<RepoSummary>
        rowKey="name"
        size="middle"
        loading={repos.isLoading}
        dataSource={repos.data ?? []}
        pagination={{ pageSize: 50, hideOnSinglePage: true }}
        rowClassName="row-link"
        onRow={(r) => ({ onClick: () => navigate(`/repositories/${r.name}`) })}
        locale={{
          emptyText: (
            <EmptyState
              icon={<Boxes size={30} />}
              title="No images yet"
              body={
                <div className="mt-2 w-[min(520px,80vw)] text-left">
                  <CodeSlab code={`docker login ${host}\ndocker tag myapp ${host}/${project.name}/myapp:v1\ndocker push ${host}/${project.name}/myapp:v1`} />
                </div>
              }
            />
          ),
        }}
        columns={[
          { title: "Repository", render: (_, r) => <span className="font-medium text-ink">{r.name}</span> },
          { title: "Tags", dataIndex: "tags", align: "right", render: (n) => <span className="tnum">{n}</span> },
          { title: "Images", dataIndex: "manifests", align: "right", render: (n) => <span className="tnum">{n}</span> },
          {
            title: "Last push",
            render: (_, r) => (
              <Tooltip title={dateTime(r.last_push)}>
                <span className="text-[13px] text-muted tnum">{timeAgo(r.last_push)}</span>
              </Tooltip>
            ),
          },
        ]}
      />
    </div>
  );
}

function Members({ project }: { project: Project }) {
  const { me } = useSession();
  const { canManage } = useProjectRole(project.name);
  const key = ["members", project.name];
  const members = useGet<Member[]>(key, `/projects/${project.name}/members`);
  const users = useGet<User[]>(["users"], "/users", me.user.is_admin);
  const [username, setUsername] = useState("");
  const [role, setRole] = useState("developer");
  const setMember = useAct((v: { username: string; role: string }) => api("PUT", `/projects/${project.name}/members`, v), {
    ok: (_, v) => `${v.username} is now ${v.role}`,
    invalidate: [key],
    onDone: () => setUsername(""),
  });
  const remove = useAct((m: Member) => api("DELETE", `/projects/${project.name}/members/${m.user_id}`), { ok: (_, m) => `${m.username} removed`, invalidate: [key] });

  return (
    <div className="grid grid-cols-1 gap-6 xl:grid-cols-[minmax(0,1fr)_340px]">
      <div className="surface-card">
        <Table<Member>
          rowKey="user_id"
          size="middle"
          loading={members.isLoading}
          dataSource={members.data ?? []}
          pagination={false}
          locale={{ emptyText: <EmptyState title="No members" body="System administrators can always reach this project." /> }}
          columns={[
            {
              title: "User",
              render: (_, m) => (
                <span className="inline-flex items-center gap-3">
                  <span className="flex h-8 w-8 items-center justify-center rounded-full bg-surface-2 font-grotesk text-[13px] font-semibold">{m.username[0].toUpperCase()}</span>
                  <span className="font-medium">{m.username}</span>
                </span>
              ),
            },
            {
              title: "Role",
              render: (_, m) =>
                canManage ? (
                  <Select size="small" value={m.role} style={{ width: 140 }} onChange={(r) => setMember.mutate({ username: m.username, role: r })} options={ROLES.map((r) => ({ value: r.value, label: r.label }))} />
                ) : (
                  <RoleBadge role={m.role} />
                ),
            },
            {
              title: "",
              align: "right",
              render: (_, m) =>
                canManage && (
                  <Popconfirm title={`Remove ${m.username} from ${project.name}?`} okText="Remove" okButtonProps={{ danger: true }} onConfirm={() => remove.mutate(m)}>
                    <button className="btn-sharp btn-ghost btn-sm" aria-label={`Remove ${m.username}`}>
                      <Trash2 size={14} />
                    </button>
                  </Popconfirm>
                ),
            },
          ]}
        />
      </div>
      <div className="space-y-6">
        {canManage && (
          <Section title="Add a member">
            <div className="space-y-3 p-5">
              {me.user.is_admin ? (
                <AutoComplete
                  className="w-full"
                  value={username}
                  onChange={setUsername}
                  placeholder="Username"
                  options={(users.data ?? []).filter((u) => !members.data?.some((m) => m.user_id === u.id)).map((u) => ({ value: u.username }))}
                  filterOption={(input, opt) => (opt?.value ?? "").includes(input.toLowerCase())}
                />
              ) : (
                <Input value={username} onChange={(e) => setUsername(e.target.value)} placeholder="Username" />
              )}
              <Select className="w-full" value={role} onChange={setRole} options={ROLES.map((r) => ({ value: r.value, label: `${r.label} — ${r.help}` }))} />
              <button className="btn-sharp btn-brick w-full" disabled={!username || setMember.isPending} onClick={() => setMember.mutate({ username, role })}>
                <UserPlus size={15} /> Add member
              </button>
            </div>
          </Section>
        )}
        <Section title="Roles">
          <Facts items={ROLES.map((r) => ({ label: r.label, value: <span className="text-muted">{r.help}</span> }))} />
        </Section>
      </div>
    </div>
  );
}

type PolicyValues = { quota_gib: number | null; block_severity: string; block_unscanned: boolean; require_signature: boolean; cosign_public_key: string };

function Policies({ project }: { project: Project }) {
  const { me } = useSession();
  const navigate = useNavigate();
  const { canManage } = useProjectRole(project.name);
  const [form] = Form.useForm<PolicyValues>();
  const signed = Form.useWatch("require_signature", form);
  const save = useAct(
    (v: PolicyValues) =>
      api("PUT", `/projects/${project.name}`, {
        quota_bytes: v.quota_gib ? Math.round(v.quota_gib * 1024 ** 3) : 0,
        block_severity: v.block_severity,
        block_unscanned: v.block_unscanned,
        require_signature: v.require_signature,
        cosign_public_key: v.cosign_public_key ?? "",
      }),
    { ok: "Policies saved", invalidate: [["project", project.name], ["projects"]] },
  );
  const del = useAct(() => api("DELETE", `/projects/${project.name}`), { ok: `Project ${project.name} deleted`, invalidate: [["projects"]], onDone: () => navigate("/projects") });
  const initial: PolicyValues = {
    quota_gib: project.quota_bytes ? +(project.quota_bytes / 1024 ** 3).toFixed(2) : null,
    block_severity: project.block_severity,
    block_unscanned: project.block_unscanned,
    require_signature: project.require_signature,
    cosign_public_key: project.cosign_public_key,
  };
  return (
    <Form<PolicyValues> form={form} initialValues={initial} onFinish={(v) => save.mutate(v)} disabled={!canManage} requiredMark={false}>
      <div className="space-y-6">
        {project.kind === "local" && (
          <Section title="Storage quota">
            <SettingRow label="Quota" help="Pushes that would take the project over its quota are refused with a clear message. Layers shared inside the project count once.">
              <Form.Item name="quota_gib" noStyle>
                <InputNumber min={0} step={1} addonAfter="GiB" placeholder="Unlimited" className="w-full" />
              </Form.Item>
            </SettingRow>
          </Section>
        )}
        <Section title="Vulnerability policy" subtitle="Checked on every pull, using the latest Trivy scan">
          <SettingRow label="Block pulls at or above" help="Clients get a 403 that names the finding. Manifest HEAD requests still work, so tools can resolve digests.">
            <Form.Item name="block_severity" noStyle>
              <Select
                className="w-full"
                options={[
                  { value: "", label: "Don't block" },
                  { value: "CRITICAL", label: "Critical" },
                  { value: "HIGH", label: "High" },
                  { value: "MEDIUM", label: "Medium" },
                  { value: "LOW", label: "Low" },
                ]}
              />
            </Form.Item>
          </SettingRow>
          <SettingRow label="Block unscanned images" help="Refuse pulls until the image has a finished scan. Turn on scan on push first, or new images can't be pulled.">
            <Form.Item name="block_unscanned" valuePropName="checked" noStyle>
              <Switch />
            </Form.Item>
          </SettingRow>
        </Section>
        <Section title="Signature policy" subtitle="cosign key-based signatures">
          <SettingRow label="Only signed images" help={<>Pulls need a valid signature from the key below, stored as a <code>sha256-&lt;digest&gt;.sig</code> tag. A signed multi-arch index covers its platforms.</>}>
            <Form.Item name="require_signature" valuePropName="checked" noStyle>
              <Switch />
            </Form.Item>
          </SettingRow>
          <SettingRow label="Public key" help={<>The <code>cosign.pub</code> from <code>cosign generate-key-pair</code>. Keyless signatures aren't supported yet.</>}>
            <Form.Item name="cosign_public_key" noStyle rules={[{ required: !!signed, message: "Paste the public key" }]}>
              <Input.TextArea rows={5} className="font-mono text-[12px]" placeholder="-----BEGIN PUBLIC KEY-----" />
            </Form.Item>
          </SettingRow>
        </Section>
        {canManage && (
          <div className="flex items-center justify-between">
            <button type="submit" className="btn-sharp btn-brick" disabled={save.isPending}>
              {save.isPending ? "Saving…" : "Save policies"}
            </button>
            {me.user.is_admin && (
              <Popconfirm title={`Delete ${project.name}?`} description="Only an empty project can be deleted." okText="Delete" okButtonProps={{ danger: true }} onConfirm={() => del.mutate()}>
                <button type="button" className="btn-sharp btn-ghost text-status-danger" disabled={false}>
                  <Trash2 size={14} /> Delete project
                </button>
              </Popconfirm>
            )}
          </div>
        )}
      </div>
    </Form>
  );
}

export default function ProjectPage() {
  const { name = "", tab = "repositories" } = useParams();
  const navigate = useNavigate();
  const { config } = useSession();
  const project = useGet<Project>(["project", name], `/projects/${encodeURIComponent(name)}`);
  const p = project.data;
  if (project.error) return <Page><EmptyState title="Project not found" body="It may have been deleted, or you're not a member." /></Page>;
  return (
    <Page>
      <PageHeader
        eyebrow={
          <span className="cursor-pointer hover:text-ink" onClick={() => navigate("/projects")}>
            Projects
          </span>
        }
        title={
          <span className="inline-flex items-center gap-3">
            {name}
            {p?.kind === "proxy" && <Badge tone="info" text={`Pull-through cache · ${p.proxy_cache}`} outline />}
          </span>
        }
        subtitle={<span className="font-mono text-[12.5px]">{config.registry_host}/{name}/&lt;image&gt;:&lt;tag&gt;</span>}
        actions={p && p.kind === "local" && <QuotaBar used={p.usage_bytes} quota={p.quota_bytes} />}
      />
      {p && (
        <>
          <Tabs
            activeKey={tab}
            onChange={(k) => navigate(k === "repositories" ? `/projects/${name}` : `/projects/${name}/${k}`)}
            items={[
              { key: "repositories", label: "Repositories" },
              { key: "members", label: "Members" },
              { key: "settings", label: "Policies & quota" },
            ]}
          />
          {tab === "repositories" && <Repositories project={p} />}
          {tab === "members" && <Members project={p} />}
          {tab === "settings" && <Policies key={JSON.stringify(p)} project={p} />}
        </>
      )}
    </Page>
  );
}
