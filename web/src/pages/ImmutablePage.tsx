import { Form, Input, Popconfirm, Table, Tooltip } from "antd";
import { Lock, Plus, Trash2 } from "lucide-react";
import { EmptyState, Section } from "../components/Bits";
import { Page, PageHeader } from "../components/PageHeader";
import { api, type ImmutableRule } from "../lib/api";
import { dateTime, timeAgo } from "../lib/format";
import { useAct, useGet } from "../lib/queries";

export default function ImmutablePage() {
  const rules = useGet<ImmutableRule[]>(["immutable"], "/immutable-rules");
  const [form] = Form.useForm<{ repo_pattern: string; tag_regex: string }>();
  const add = useAct((v: { repo_pattern: string; tag_regex: string }) => api("POST", "/immutable-rules", v), { ok: "Rule added", invalidate: [["immutable"]], onDone: () => form.resetFields() });
  const del = useAct((r: ImmutableRule) => api("DELETE", `/immutable-rules/${r.id}`), { ok: "Rule deleted", invalidate: [["immutable"]] });
  return (
    <Page>
      <PageHeader title="Tag immutability" subtitle="A protected tag is written once. Overwriting it, deleting it or deleting its image is refused, and retention never removes it." />
      <div className="grid grid-cols-1 gap-6 xl:grid-cols-[minmax(0,1fr)_360px]">
        <div className="surface-card">
          <Table<ImmutableRule>
            rowKey="id"
            size="middle"
            loading={rules.isLoading}
            dataSource={rules.data ?? []}
            pagination={false}
            locale={{ emptyText: <EmptyState icon={<Lock size={30} />} title="No rules" body="Every tag can be overwritten. Release tags usually shouldn't be." /> }}
            columns={[
              { title: "Repositories", render: (_, r) => <span className="code-pill">{r.repo_pattern}</span> },
              { title: "Tags matching", render: (_, r) => <span className="code-pill">{r.tag_regex}</span> },
              {
                title: "Added",
                render: (_, r) => (
                  <Tooltip title={dateTime(r.created_at)}>
                    <span className="text-[13px] text-muted">{timeAgo(r.created_at)}</span>
                  </Tooltip>
                ),
              },
              {
                title: "",
                align: "right",
                render: (_, r) => (
                  <Popconfirm title="Delete this rule?" description="Matching tags can be overwritten again." okText="Delete" okButtonProps={{ danger: true }} onConfirm={() => del.mutate(r)}>
                    <button className="btn-sharp btn-ghost btn-sm" aria-label="Delete rule">
                      <Trash2 size={14} />
                    </button>
                  </Popconfirm>
                ),
              },
            ]}
          />
        </div>
        <Section title="Add a rule">
          <Form form={form} layout="vertical" requiredMark={false} className="p-5" initialValues={{ repo_pattern: "**", tag_regex: "^v\\d+\\.\\d+\\.\\d+$" }} onFinish={(v) => add.mutate(v)}>
            <Form.Item name="repo_pattern" label="Repositories" rules={[{ required: true }]} extra={<><code>**</code> all, <code>apps/**</code> one project.</>}>
              <Input className="font-mono" />
            </Form.Item>
            <Form.Item name="tag_regex" label="Tag regex" rules={[{ required: true }]} extra="Semantic versions are a common choice.">
              <Input className="font-mono" />
            </Form.Item>
            <button type="submit" className="btn-sharp btn-brick w-full" disabled={add.isPending}>
              <Plus size={15} /> Add rule
            </button>
          </Form>
        </Section>
      </div>
    </Page>
  );
}
