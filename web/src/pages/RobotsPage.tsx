import { Checkbox, Drawer, Form, Input, Popconfirm, Table, Tooltip } from "antd";
import { Bot, Plus, Trash2 } from "lucide-react";
import { useState } from "react";
import { CodeSlab, EmptyState, OneTimeSecret } from "../components/Bits";
import { Page, PageHeader } from "../components/PageHeader";
import { api, type Permission, type Robot } from "../lib/api";
import { dateTime, timeAgo } from "../lib/format";
import { useAct, useGet } from "../lib/queries";
import { useSession } from "../lib/session";

type Values = { name: string; description: string; permissions: Permission[] };

function RobotDrawer({ open, onClose }: { open: boolean; onClose: () => void }) {
  const { config } = useSession();
  const [form] = Form.useForm<Values>();
  const [created, setCreated] = useState<{ name: string; secret: string } | null>(null);
  const create = useAct((v: Values) => api<{ secret: string }>("POST", "/robots", v), { invalidate: [["robots"]], onDone: (r, v) => setCreated({ name: v.name, secret: r.secret }) });
  const close = () => {
    setCreated(null);
    onClose();
  };
  return (
    <Drawer
      open={open}
      onClose={close}
      width={640}
      title={created ? `Robot ${created.name} created` : "New robot account"}
      destroyOnHidden
      footer={
        <div className="drawer-footer">
          {created ? (
            <button className="btn-sharp btn-primary" onClick={close}>
              Done
            </button>
          ) : (
            <>
              <button className="btn-sharp btn-secondary" onClick={close}>
                Cancel
              </button>
              <button className="btn-sharp btn-brick" onClick={() => form.submit()} disabled={create.isPending}>
                {create.isPending ? "Creating…" : "Create robot"}
              </button>
            </>
          )}
        </div>
      }
    >
      {created ? (
        <div className="space-y-5">
          <p className="mt-0 text-[13px]">
            Username <span className="code-pill">{created.name}</span>
          </p>
          <OneTimeSecret value={created.secret} />
          <CodeSlab code={`echo "$ROBOT_SECRET" | docker login ${config.registry_host} -u ${created.name} --password-stdin`} />
        </div>
      ) : (
        <Form<Values> form={form} layout="vertical" requiredMark={false} initialValues={{ permissions: [{ repo_pattern: "", actions: ["pull"] }] }} onFinish={(v) => create.mutate(v)}>
          <Form.Item name="name" label="Name" normalize={(v: string) => v?.toLowerCase()} rules={[{ required: true, message: "Name the robot" }]}>
            <Input autoFocus placeholder="ci-apps" />
          </Form.Item>
          <Form.Item name="description" label="Description">
            <Input placeholder="GitHub Actions for the apps repo" />
          </Form.Item>
          <p className="eyebrow mb-1">Permissions</p>
          <p className="mb-3 mt-0 text-[12px] text-muted">
            <code className="code-pill">*</code> matches one path segment, <code className="code-pill">**</code> any depth. Push includes pull.
          </p>
          <Form.List name="permissions">
            {(fields, { add, remove }) => (
              <div className="surface-card">
                {fields.map((f) => (
                  <div key={f.key} className="grid grid-cols-[1fr_auto_36px] items-center gap-3 border-0 border-b border-solid border-line-hair px-3 py-2.5">
                    <Form.Item name={[f.name, "repo_pattern"]} className="mb-0" rules={[{ required: true, message: "Pattern" }]}>
                      <Input className="font-mono" placeholder="apps/**" />
                    </Form.Item>
                    <Form.Item name={[f.name, "actions"]} className="mb-0" rules={[{ required: true, type: "array", min: 1, message: "Pick one" }]}>
                      <Checkbox.Group options={["pull", "push", "delete"]} />
                    </Form.Item>
                    <button type="button" className="btn-sharp btn-ghost btn-sm" disabled={fields.length < 2} onClick={() => remove(f.name)} aria-label="Remove pattern">
                      <Trash2 size={14} />
                    </button>
                  </div>
                ))}
                <div className="px-3 py-2">
                  <button type="button" className="btn-sharp btn-ghost btn-sm" onClick={() => add({ repo_pattern: "", actions: ["pull"] })}>
                    <Plus size={14} /> Add pattern
                  </button>
                </div>
              </div>
            )}
          </Form.List>
        </Form>
      )}
    </Drawer>
  );
}

export default function RobotsPage() {
  const robots = useGet<Robot[]>(["robots"], "/robots");
  const [creating, setCreating] = useState(false);
  const del = useAct((r: Robot) => api("DELETE", `/robots/${r.name}`), { ok: (_, r) => `${r.name} deleted`, invalidate: [["robots"]] });
  return (
    <Page>
      <PageHeader
        title="Robot accounts"
        subtitle="Credentials for CI and clusters, limited to the repositories they need. Use them with docker login or as a Kubernetes image pull secret."
        actions={
          <button className="btn-sharp btn-brick" onClick={() => setCreating(true)}>
            <Plus size={15} /> New robot
          </button>
        }
      />
      <div className="surface-card">
        <Table<Robot>
          rowKey="id"
          size="middle"
          loading={robots.isLoading}
          dataSource={robots.data ?? []}
          pagination={false}
          scroll={{ x: "max-content" }}
          locale={{ emptyText: <EmptyState icon={<Bot size={30} />} title="No robots" body="Create one for each pipeline or cluster." /> }}
          columns={[
            {
              title: "Name",
              render: (_, r) => (
                <div>
                  <div className="font-medium">{r.name}</div>
                  {r.description && <div className="text-[12px] text-muted">{r.description}</div>}
                </div>
              ),
            },
            {
              title: "Can",
              render: (_, r) => (
                <div className="space-y-1">
                  {r.permissions.map((p) => (
                    <div key={p.repo_pattern} className="flex items-center gap-2 text-[12.5px]">
                      <span className="code-pill">{p.repo_pattern}</span>
                      <span className="text-muted">{p.actions.join(", ")}</span>
                    </div>
                  ))}
                </div>
              ),
            },
            {
              title: "Last used",
              render: (_, r) => (
                <Tooltip title={dateTime(r.last_used_at)}>
                  <span className="text-[13px] text-muted">{timeAgo(r.last_used_at)}</span>
                </Tooltip>
              ),
            },
            {
              title: "",
              align: "right",
              render: (_, r) => (
                <Popconfirm title={`Delete ${r.name}?`} description="Anything using its secret stops working." okText="Delete" okButtonProps={{ danger: true }} onConfirm={() => del.mutate(r)}>
                  <button className="btn-sharp btn-ghost btn-sm" aria-label={`Delete ${r.name}`}>
                    <Trash2 size={14} />
                  </button>
                </Popconfirm>
              ),
            },
          ]}
        />
      </div>
      <RobotDrawer open={creating} onClose={() => setCreating(false)} />
    </Page>
  );
}
