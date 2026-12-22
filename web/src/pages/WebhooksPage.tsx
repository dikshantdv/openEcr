import { Checkbox, Drawer, Form, Input, Popconfirm, Select, Switch, Table, Tooltip } from "antd";
import { History, Plus, Send, Trash2, Webhook as WebhookIcon } from "lucide-react";
import { useState } from "react";
import { Badge } from "../components/Badges";
import { CodeSlab, EmptyState } from "../components/Bits";
import { Page, PageHeader } from "../components/PageHeader";
import { api, type Delivery, type Webhook } from "../lib/api";
import { dateTime, timeAgo } from "../lib/format";
import { useAct, useGet, useProjects } from "../lib/queries";
import { httpUrl } from "../lib/forms";
import { useSession } from "../lib/session";

type Values = { name: string; url: string; project: string; secret: string; events: string[] };

function WebhookDrawer({ open, onClose }: { open: boolean; onClose: () => void }) {
  const { config } = useSession();
  const projects = useProjects();
  const [form] = Form.useForm<Values>();
  const create = useAct((v: Values) => api("POST", "/webhooks", v), { ok: "Webhook created", invalidate: [["webhooks"]], onDone: onClose });
  return (
    <Drawer
      open={open}
      onClose={onClose}
      width={540}
      title="New webhook"
      destroyOnHidden
      footer={
        <div className="drawer-footer">
          <button className="btn-sharp btn-secondary" onClick={onClose}>
            Cancel
          </button>
          <button className="btn-sharp btn-brick" onClick={() => form.submit()} disabled={create.isPending}>
            {create.isPending ? "Creating…" : "Create webhook"}
          </button>
        </div>
      }
    >
      <Form<Values> form={form} layout="vertical" requiredMark={false} initialValues={{ name: "", url: "", project: "", secret: "", events: ["artifact.pushed"] }} onFinish={(v) => create.mutate(v)}>
        <Form.Item name="name" label="Name">
          <Input placeholder="Deploy on push" autoFocus />
        </Form.Item>
        <Form.Item name="url" label="URL" rules={[{ required: true, message: "Enter the URL" }, httpUrl()]}>
          <Input placeholder="https://ci.example.com/hooks/registry" />
        </Form.Item>
        <Form.Item name="project" label="Project">
          <Select options={[{ value: "", label: "All projects" }, ...(projects.data ?? []).map((p) => ({ value: p.name, label: p.name }))]} />
        </Form.Item>
        <Form.Item name="secret" label="Signing secret" extra={<>Optional. Each request then carries <code>X-Openecr-Signature: sha256=&lt;HMAC of the body&gt;</code>.</>}>
          <Input.Password autoComplete="new-password" />
        </Form.Item>
        <Form.Item name="events" label="Events" rules={[{ required: true, type: "array", min: 1, message: "Pick at least one event" }]}>
          <Checkbox.Group className="grid grid-cols-1 gap-2 sm:grid-cols-2" options={config.webhook_events.map((e) => ({ value: e, label: <span className="font-mono text-[12.5px]">{e}</span> }))} />
        </Form.Item>
      </Form>
    </Drawer>
  );
}

function DeliveriesDrawer({ hook, onClose }: { hook: Webhook | null; onClose: () => void }) {
  const deliveries = useGet<Delivery[]>(["deliveries", hook?.id], `/webhooks/${hook?.id}/deliveries`, !!hook);
  return (
    <Drawer open={!!hook} onClose={onClose} width={820} title={hook ? `Deliveries · ${hook.name || hook.url}` : ""} destroyOnHidden extra={<button className="btn-sharp btn-secondary btn-sm" onClick={() => void deliveries.refetch()}>Refresh</button>}>
      <div className="surface-card">
        <Table<Delivery>
          rowKey="id"
          size="small"
          loading={deliveries.isLoading}
          dataSource={deliveries.data ?? []}
          pagination={{ pageSize: 50, hideOnSinglePage: true }}
          expandable={{ expandedRowRender: (d) => <CodeSlab code={(() => { try { return JSON.stringify(JSON.parse(d.payload), null, 2); } catch { return d.payload; } })()} /> }}
          locale={{ emptyText: <EmptyState title="Nothing sent yet" body="Use Ping to send a test event." /> }}
          columns={[
            {
              title: "When",
              render: (_, d) => (
                <Tooltip title={dateTime(d.created_at)}>
                  <span className="text-[13px] tnum">{timeAgo(d.created_at)}</span>
                </Tooltip>
              ),
            },
            { title: "Event", render: (_, d) => <span className="font-mono text-[12px]">{d.event}</span> },
            { title: "Status", render: (_, d) => (d.status === "delivered" ? <Badge tone="success" text="Delivered" outline /> : d.status === "failed" ? <Badge tone="danger" text="Failed" /> : <Badge tone="warning" text="Retrying" />) },
            { title: "Attempts", dataIndex: "attempts", align: "right" },
            { title: "Response", render: (_, d) => <span className="text-[12.5px]">{d.response_code || ""} {d.error && <span className="text-status-danger">{d.error}</span>}</span> },
          ]}
        />
      </div>
    </Drawer>
  );
}

export default function WebhooksPage() {
  const hooks = useGet<Webhook[]>(["webhooks"], "/webhooks");
  const [creating, setCreating] = useState(false);
  const [deliveries, setDeliveries] = useState<Webhook | null>(null);
  const toggle = useAct((w: Webhook) => api("PATCH", `/webhooks/${w.id}`, { enabled: !w.enabled }), { invalidate: [["webhooks"]] });
  const ping = useAct((w: Webhook) => api("POST", `/webhooks/${w.id}/ping`), { ok: "Ping queued; check deliveries" });
  const del = useAct((w: Webhook) => api("DELETE", `/webhooks/${w.id}`), { ok: "Webhook deleted", invalidate: [["webhooks"]] });
  return (
    <Page>
      <PageHeader
        title="Webhooks"
        subtitle="POST a JSON event to your systems when images are pushed, pulled, deleted or scanned. Failed deliveries retry up to 5 times with backoff."
        actions={
          <button className="btn-sharp btn-brick" onClick={() => setCreating(true)}>
            <Plus size={15} /> New webhook
          </button>
        }
      />
      <div className="surface-card">
        <Table<Webhook>
          rowKey="id"
          size="middle"
          loading={hooks.isLoading}
          dataSource={hooks.data ?? []}
          pagination={false}
          scroll={{ x: "max-content" }}
          rowClassName={(w) => (w.enabled ? "" : "row-dim")}
          locale={{ emptyText: <EmptyState icon={<WebhookIcon size={30} />} title="No webhooks" body="Trigger deploys or notify chat when images change." /> }}
          columns={[
            {
              title: "Name",
              render: (_, w) => (
                <span className="inline-flex items-center gap-2">
                  <span className="font-medium">{w.name || "Untitled"}</span>
                  {w.has_secret && <Badge tone="info" text="Signed" outline dot={false} />}
                </span>
              ),
            },
            { title: "URL", render: (_, w) => <span className="code-pill">{w.url}</span> },
            { title: "Scope", render: (_, w) => <span className="text-[13px]">{w.project || "All projects"}</span> },
            {
              title: "Events",
              render: (_, w) => (
                <span className="inline-flex flex-wrap gap-1">
                  {w.events.map((e) => (
                    <span key={e} className="code-pill">
                      {e}
                    </span>
                  ))}
                </span>
              ),
            },
            { title: "On", render: (_, w) => <Switch size="small" checked={w.enabled} onChange={() => toggle.mutate(w)} /> },
            {
              title: "",
              align: "right",
              render: (_, w) => (
                <span className="inline-flex gap-1">
                  <Tooltip title="Send a test event">
                    <button className="btn-sharp btn-ghost btn-sm" onClick={() => ping.mutate(w)}>
                      <Send size={14} />
                    </button>
                  </Tooltip>
                  <Tooltip title="Deliveries">
                    <button className="btn-sharp btn-ghost btn-sm" onClick={() => setDeliveries(w)}>
                      <History size={14} />
                    </button>
                  </Tooltip>
                  <Popconfirm title={`Delete ${w.name || "this webhook"}?`} okText="Delete" okButtonProps={{ danger: true }} onConfirm={() => del.mutate(w)}>
                    <button className="btn-sharp btn-ghost btn-sm" aria-label="Delete webhook">
                      <Trash2 size={14} />
                    </button>
                  </Popconfirm>
                </span>
              ),
            },
          ]}
        />
      </div>
      <WebhookDrawer open={creating} onClose={() => setCreating(false)} />
      <DeliveriesDrawer hook={deliveries} onClose={() => setDeliveries(null)} />
    </Page>
  );
}
