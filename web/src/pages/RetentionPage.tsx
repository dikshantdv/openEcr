import { Drawer, Form, Input, InputNumber, Popconfirm, Switch, Table, Tooltip } from "antd";
import { Pencil, Play, Plus, ScanEye, Timer, Trash2 } from "lucide-react";
import { useState } from "react";
import { Badge, OnOffBadge } from "../components/Badges";
import { EmptyState, Section, SettingRow } from "../components/Bits";
import { KpiCard } from "../components/KpiCard";
import { Page, PageHeader } from "../components/PageHeader";
import { DurationInput, durationSeconds, JobHistory, SettingsForm } from "../components/Settings";
import { api, type KeepRule, type RetentionItem, type RetentionPolicy, type RetentionSettings } from "../lib/api";
import { everyWords, shortDigest, timeAgo, timeUntil } from "../lib/format";
import { useAct, useGet, useJobs, useSettings } from "../lib/queries";

const ruleText = (r: KeepRule) => {
  const parts: string[] = [];
  if (r.keep_last) parts.push(`the newest ${r.keep_last}`);
  if (r.pushed_within) parts.push(`pushed in the last ${r.pushed_within}`);
  if (r.pulled_within) parts.push(`pulled in the last ${r.pulled_within}`);
  return parts.length ? parts.join(" or ") : "all of them";
};

type PolicyValues = { name: string; repo_pattern: string; enabled: boolean; untagged_grace: string; rules: KeepRule[] };

function PolicyDrawer({ policy, open, onClose }: { policy: RetentionPolicy | null; open: boolean; onClose: () => void }) {
  const [form] = Form.useForm<PolicyValues>();
  const save = useAct(
    (v: PolicyValues) => {
      const body = {
        ...v,
        untagged_grace: v.untagged_grace?.trim() || "0s",
        rules: v.rules.map((r) => ({
          tag_regex: r.tag_regex,
          ...(r.keep_last ? { keep_last: Number(r.keep_last) } : {}),
          ...(r.pushed_within ? { pushed_within: r.pushed_within } : {}),
          ...(r.pulled_within ? { pulled_within: r.pulled_within } : {}),
        })),
      };
      return policy ? api("PUT", `/retention/policies/${policy.id}`, body) : api("POST", "/retention/policies", body);
    },
    { ok: policy ? "Policy saved" : "Policy created", invalidate: [["policies"]], onDone: onClose },
  );
  const initial: PolicyValues = policy
    ? { ...policy, untagged_grace: policy.untagged_grace && policy.untagged_grace !== "0s" ? policy.untagged_grace : "" }
    : { name: "", repo_pattern: "**", enabled: true, untagged_grace: "7d", rules: [{ tag_regex: "^v\\d+", keep_last: 10 }, { tag_regex: ".*", pushed_within: "14d" }] };
  return (
    <Drawer
      open={open}
      onClose={onClose}
      width={760}
      title={policy ? `Edit ${policy.name}` : "New retention policy"}
      destroyOnHidden
      footer={
        <div className="drawer-footer">
          <button className="btn-sharp btn-secondary" onClick={onClose}>
            Cancel
          </button>
          <button className="btn-sharp btn-brick" onClick={() => form.submit()} disabled={save.isPending}>
            {save.isPending ? "Saving…" : policy ? "Save policy" : "Create policy"}
          </button>
        </div>
      }
    >
      <p className="mt-0 text-[13px] text-muted">
        A tag is kept if any rule keeps it. Everything else in the matching repositories is deleted when retention runs. Immutable tags are always kept, and signatures, SBOMs and platform
        images follow their image.
      </p>
      <Form<PolicyValues> form={form} layout="vertical" requiredMark={false} initialValues={initial} onFinish={(v) => save.mutate(v)}>
        <div className="grid grid-cols-1 gap-x-4 md:grid-cols-2">
          <Form.Item name="name" label="Name" rules={[{ required: true, message: "Name the policy" }]}>
            <Input placeholder="Apps cleanup" autoFocus />
          </Form.Item>
          <Form.Item name="repo_pattern" label="Repositories" rules={[{ required: true }]} extra={<>Glob: <code>apps/**</code>, <code>apps/*</code>, <code>**</code> for all.</>}>
            <Input className="font-mono" />
          </Form.Item>
        </div>
        <p className="eyebrow mb-2">Keep rules</p>
        <Form.List name="rules">
          {(fields, { add, remove }) => (
            <div className="surface-card mb-2">
              <div className="grid grid-cols-[1.4fr_0.8fr_0.9fr_0.9fr_36px] gap-2 border-0 border-b border-solid border-line-hair bg-surface-2 px-3 py-2 font-grotesk text-[10.5px] font-semibold uppercase tracking-wider text-muted">
                <span>Tag regex</span>
                <span>Keep newest</span>
                <span>Pushed within</span>
                <span>Pulled within</span>
                <span />
              </div>
              {fields.map((f) => (
                <div key={f.key} className="grid grid-cols-[1.4fr_0.8fr_0.9fr_0.9fr_36px] items-start gap-2 border-0 border-b border-solid border-line-hair px-3 py-2">
                  <Form.Item name={[f.name, "tag_regex"]} className="mb-0" rules={[{ required: true, message: "Regex" }]}>
                    <Input className="font-mono" placeholder="^v\d+\.\d+" />
                  </Form.Item>
                  <Form.Item name={[f.name, "keep_last"]} className="mb-0">
                    <InputNumber min={0} className="w-full" placeholder="—" />
                  </Form.Item>
                  <Form.Item name={[f.name, "pushed_within"]} className="mb-0" rules={[{ pattern: /^\d+[dhm]$/, message: "e.g. 14d" }]}>
                    <Input placeholder="14d" />
                  </Form.Item>
                  <Form.Item name={[f.name, "pulled_within"]} className="mb-0" rules={[{ pattern: /^\d+[dhm]$/, message: "e.g. 30d" }]}>
                    <Input placeholder="30d" />
                  </Form.Item>
                  <button type="button" className="btn-sharp btn-ghost btn-sm" disabled={fields.length < 2} onClick={() => remove(f.name)} aria-label="Remove rule">
                    <Trash2 size={14} />
                  </button>
                </div>
              ))}
              <div className="px-3 py-2">
                <button type="button" className="btn-sharp btn-ghost btn-sm" onClick={() => add({ tag_regex: ".*" })}>
                  <Plus size={14} /> Add rule
                </button>
              </div>
            </div>
          )}
        </Form.List>
        <p className="mb-6 text-[12px] text-muted">Conditions in one rule are OR'd. A rule with none keeps every matching tag. Durations: 12h, 7d, 30d.</p>
        <div className="grid grid-cols-1 gap-x-4 md:grid-cols-2">
          <Form.Item name="untagged_grace" label="Delete untagged images older than" extra="Leave empty to never touch untagged images." rules={[{ pattern: /^(\d+[dhm])?$/, message: "e.g. 7d" }]}>
            <Input placeholder="7d" />
          </Form.Item>
          <Form.Item name="enabled" label="Enabled" valuePropName="checked">
            <Switch />
          </Form.Item>
        </div>
      </Form>
    </Drawer>
  );
}

function PreviewDrawer({ preview, onClose }: { preview: { items: RetentionItem[]; summary: any; dry: boolean } | null; onClose: () => void }) {
  const s = preview?.summary ?? {};
  return (
    <Drawer open={!!preview} onClose={onClose} width={900} title={preview?.dry ? "Dry run: what would be deleted" : "Retention run: deleted"}>
      {preview && (
        <>
          <div className="mb-5 grid grid-cols-2 gap-3 md:grid-cols-4">
            <KpiCard headline label="Tags" value={s.tags_deleted ?? 0} caption={preview.dry ? "would be removed" : "removed"} tone={s.tags_deleted ? "warning" : "ink"} />
            <KpiCard label="Images" value={s.manifests_deleted ?? 0} caption={preview.dry ? "would be deleted" : "deleted"} />
            <KpiCard label="Tags kept" value={s.tags_kept ?? 0} />
            <KpiCard label="Errors" value={s.errors ?? 0} tone={s.errors ? "danger" : "ink"} caption={`${s.repositories ?? 0} repositories checked`} />
          </div>
          <div className="surface-card">
            <Table<RetentionItem>
              rowKey={(it, i) => `${it.repository}${it.digest}${it.tag}${i}`}
              size="small"
              dataSource={preview.items}
              pagination={{ pageSize: 100, hideOnSinglePage: true }}
              locale={{ emptyText: <EmptyState title="Nothing to delete" body="Every tag is kept by a rule." /> }}
              columns={[
                { title: "Repository", dataIndex: "repository", render: (r) => <span className="font-medium">{r}</span> },
                {
                  title: "What",
                  render: (_, it) =>
                    it.action === "delete_tag" ? (
                      <span>
                        Tag <span className="code-pill">{it.tag}</span>
                      </span>
                    ) : (
                      <span>Image {it.tags?.length ? <span className="code-pill">{it.tags.join(", ")}</span> : <span className="text-muted">(untagged)</span>}</span>
                    ),
                },
                { title: "Digest", render: (_, it) => <span className="code-pill">{shortDigest(it.digest)}</span> },
                { title: "Why", render: (_, it) => <span className="text-[12.5px] text-muted">{it.reason}{it.error && <span className="block text-status-danger">{it.error}</span>}</span> },
              ]}
            />
          </div>
        </>
      )}
    </Drawer>
  );
}

export default function RetentionPage() {
  const settings = useSettings();
  const policies = useGet<RetentionPolicy[]>(["policies"], "/retention/policies");
  const jobs = useJobs("retention");
  const [editing, setEditing] = useState<RetentionPolicy | null | "new">(null);
  const [preview, setPreview] = useState<{ items: RetentionItem[]; summary: any; dry: boolean } | null>(null);
  const run = useAct((dry: boolean) => api<{ items: RetentionItem[]; summary: any }>("POST", "/retention/run", { dry_run: dry }), {
    invalidate: [["jobs", "retention"], ["settings"], ["stats"]],
    onDone: (r, dry) => setPreview({ items: r.items ?? [], summary: r.summary, dry }),
  });
  const del = useAct((p: RetentionPolicy) => api("DELETE", `/retention/policies/${p.id}`), { ok: "Policy deleted", invalidate: [["policies"]] });
  const r = settings.data?.retention;
  const last = settings.data?.status.last_retention;
  const list = policies.data ?? [];

  return (
    <Page>
      <PageHeader
        title="Retention"
        subtitle="Delete old tags by regex, count and age, like ECR lifecycle rules. Always preview first."
        actions={
          <>
            <button className="btn-sharp btn-secondary" onClick={() => run.mutate(true)} disabled={run.isPending}>
              <ScanEye size={15} /> Preview
            </button>
            <Popconfirm title="Run retention now?" description="Tags and images no policy keeps are deleted." okText="Run now" okButtonProps={{ danger: true }} onConfirm={() => run.mutate(false)}>
              <button className="btn-sharp btn-secondary" disabled={run.isPending}>
                <Play size={15} /> Run now
              </button>
            </Popconfirm>
            <button className="btn-sharp btn-brick" onClick={() => setEditing("new")}>
              <Plus size={15} /> New policy
            </button>
          </>
        }
      />

      <div className="mb-6 grid grid-cols-1 gap-4 md:grid-cols-3">
        <KpiCard headline label="Policies" value={policies.isLoading ? "…" : list.length} caption={`${list.filter((p) => p.enabled).length} enabled`} />
        <KpiCard label="Next scheduled run" value={r?.enabled ? timeUntil(settings.data?.status.next_retention) : "Off"} caption={r?.enabled ? everyWords(r.interval) : "Only when you press Run now"} />
        <KpiCard
          label="Last run"
          value={last ? `${last.summary?.tags_deleted ?? 0} tags` : "Never"}
          caption={last ? `${last.dry_run ? "would be deleted (preview)" : "deleted"} · ${timeAgo(last.started_at)}` : "No run yet"}
        />
      </div>

      <div className="grid grid-cols-1 gap-6 xl:grid-cols-[minmax(0,1.6fr)_minmax(0,1fr)]">
        <div className="space-y-4">
          {!policies.isLoading && list.length === 0 && (
            <div className="surface-card">
              <EmptyState icon={<Timer size={30} />} title="No policies" body="Nothing is ever deleted automatically until you add one." action={<button className="btn-sharp btn-brick" onClick={() => setEditing("new")}><Plus size={15} /> New policy</button>} />
            </div>
          )}
          {list.map((p) => (
            <Section
              key={p.id}
              title={
                <span className="inline-flex items-center gap-2">
                  {p.name} <span className="code-pill">{p.repo_pattern}</span>
                </span>
              }
              actions={
                <>
                  <OnOffBadge on={p.enabled} onText="Enabled" offText="Disabled" />
                  <Tooltip title="Edit">
                    <button className="btn-sharp btn-ghost btn-sm" onClick={() => setEditing(p)}>
                      <Pencil size={14} />
                    </button>
                  </Tooltip>
                  <Popconfirm title={`Delete ${p.name}?`} okText="Delete" okButtonProps={{ danger: true }} onConfirm={() => del.mutate(p)}>
                    <button className="btn-sharp btn-ghost btn-sm">
                      <Trash2 size={14} />
                    </button>
                  </Popconfirm>
                </>
              }
            >
              <ul className="m-0 px-5 py-3" style={{ listStyle: "none" }}>
                {p.rules.map((rule, i) => (
                  <li key={i} className="flex items-start gap-3 py-1.5 text-[13px]">
                    <Badge tone="success" text="Keep" outline dot={false} />
                    <span>
                      tags matching <span className="code-pill">{rule.tag_regex}</span>: {ruleText(rule)}
                    </span>
                  </li>
                ))}
                <li className="flex items-start gap-3 py-1.5 text-[13px]">
                  <Badge tone={p.untagged_grace && p.untagged_grace !== "0s" ? "warning" : "neutral"} text="Untagged" outline dot={false} />
                  <span className="text-muted">{p.untagged_grace && p.untagged_grace !== "0s" ? `deleted once older than ${p.untagged_grace}` : "left alone"}</span>
                </li>
              </ul>
            </Section>
          ))}
        </div>

        {r && (
          <SettingsForm<RetentionSettings> section="retention" title="Schedule" subtitle="When policies run on their own" initialValues={r}>
            <SettingRow label="Run on a schedule" help="Off means policies only run when you press Run now.">
              <Form.Item name="enabled" valuePropName="checked" noStyle>
                <Switch />
              </Form.Item>
            </SettingRow>
            <SettingRow label="How often" help="Space freed by retention is reclaimed by the next garbage collection.">
              <Form.Item
                name="interval"
                className="mb-0"
                rules={[{ validator: (_, v) => ((durationSeconds(v) ?? 0) >= 600 ? Promise.resolve() : Promise.reject(new Error("At least 10 minutes"))) }]}
              >
                <DurationInput />
              </Form.Item>
            </SettingRow>
          </SettingsForm>
        )}
      </div>

      <div className="mt-6">
        <JobHistory
          jobs={jobs.data}
          loading={jobs.isLoading}
          result={(j) => `${j.summary.tags_deleted} tags and ${j.summary.manifests_deleted} images ${j.dry_run ? "would be deleted" : "deleted"} · ${j.summary.tags_kept} kept`}
        />
      </div>
      <PolicyDrawer key={editing === "new" ? "new" : (editing?.id ?? "none")} policy={editing === "new" ? null : editing} open={editing !== null} onClose={() => setEditing(null)} />
      <PreviewDrawer preview={preview} onClose={() => setPreview(null)} />
    </Page>
  );
}
