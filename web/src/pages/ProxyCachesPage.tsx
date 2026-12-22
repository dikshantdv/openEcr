import { Drawer, Form, Input, Popconfirm, Switch, Table, Tooltip } from "antd";
import { CloudDownload, Pencil, Plus, Trash2 } from "lucide-react";
import { useState } from "react";
import { useNavigate } from "react-router-dom";
import { Badge } from "../components/Badges";
import { CodeSlab, EmptyState, Section, SettingsSource } from "../components/Bits";
import { Page, PageHeader } from "../components/PageHeader";
import type { ProxyCache } from "../lib/api";
import { useResetSettings, useSaveSettings, useSettings } from "../lib/queries";
import { httpUrl } from "../lib/forms";

const strip = (c: ProxyCache) => ({ name: c.name, url: c.url, library: c.library });

function CacheDrawer({ cache, open, onClose, all }: { cache: ProxyCache | null; open: boolean; onClose: () => void; all: ProxyCache[] }) {
  const [form] = Form.useForm<ProxyCache>();
  const save = useSaveSettings("proxy_caches", cache ? "Cache updated" : "Cache added");
  const name = Form.useWatch("name", form) || "<name>";
  return (
    <Drawer
      open={open}
      onClose={onClose}
      width={600}
      title={cache ? `Edit ${cache.name}` : "Add a proxy cache"}
      destroyOnHidden
      footer={
        <div className="drawer-footer">
          <button className="btn-sharp btn-secondary" onClick={onClose}>
            Cancel
          </button>
          <button className="btn-sharp btn-brick" onClick={() => form.submit()} disabled={save.isPending}>
            {save.isPending ? "Saving…" : cache ? "Save" : "Add cache"}
          </button>
        </div>
      }
    >
      <Form<ProxyCache>
        form={form}
        layout="vertical"
        requiredMark={false}
        initialValues={cache ?? { name: "", url: "", library: false }}
        onFinish={(v) => {
          const next = cache ? all.map((c) => (c.name === cache.name ? v : c)) : [...all, v];
          save.mutate(next.map(strip), { onSuccess: onClose });
        }}
      >
        <Form.Item
          name="name"
          label="Name"
          normalize={(v: string) => v?.toLowerCase()}
          rules={[
            { required: true, message: "Name the cache" },
            { pattern: /^[a-z0-9]+(?:[._-][a-z0-9]+)*$/, message: "Lowercase letters, digits and . _ -" },
          ]}
          extra={cache?.projects?.length ? "Projects refer to the cache by name, so it can't be renamed while they use it." : "Projects pick a cache by this name."}
        >
          <Input placeholder="dockerhub" disabled={!!cache?.projects?.length} autoFocus />
        </Form.Item>
        <Form.Item name="url" label="Cache URL" rules={[{ required: true, message: "Enter the cache's internal URL" }, httpUrl()]} extra="Where the gateway reaches the cache, usually a container on the same network.">
          <Input placeholder="http://cache-dockerhub:5000" />
        </Form.Item>
        <Form.Item name="library" label="Docker Hub official images" valuePropName="checked" extra='Turn on for Docker Hub, so "hub/redis" pulls "library/redis".'>
          <Switch />
        </Form.Item>
      </Form>
      <p className="eyebrow mb-2 mt-2">Run the cache</p>
      <p className="mt-0 text-[13px] text-muted">Each upstream is a Distribution container in proxy mode with its own storage. Add it next to the gateway:</p>
      <CodeSlab
        code={`cache-${name}:
  image: registry:3
  restart: unless-stopped
  environment:
    REGISTRY_PROXY_REMOTEURL: https://registry-1.docker.io
    REGISTRY_PROXY_TTL: 168h
    # REGISTRY_PROXY_USERNAME / REGISTRY_PROXY_PASSWORD for private upstreams
  volumes:
    - cache-${name}-data:/var/lib/registry`}
      />
    </Drawer>
  );
}

export default function ProxyCachesPage() {
  const navigate = useNavigate();
  const settings = useSettings();
  const save = useSaveSettings("proxy_caches", "Cache removed");
  const reset = useResetSettings("proxy_caches");
  const [editing, setEditing] = useState<ProxyCache | null | "new">(null);
  const caches = settings.data?.proxy_caches ?? [];
  return (
    <Page>
      <PageHeader
        title="Proxy caches"
        subtitle="Mirror Docker Hub, GHCR or any registry. The first pull fetches an image upstream; later pulls are served locally, which avoids Docker Hub rate limits."
        actions={
          <button className="btn-sharp btn-brick" onClick={() => setEditing("new")}>
            <Plus size={15} /> Add cache
          </button>
        }
      />
      <Section title="Upstreams" actions={<SettingsSource saved={settings.data?.saved.proxy_caches} onReset={() => reset.mutate()} resetting={reset.isPending} />}>
        <Table<ProxyCache>
          rowKey="name"
          size="middle"
          loading={settings.isLoading}
          dataSource={caches}
          pagination={false}
          locale={{ emptyText: <EmptyState icon={<CloudDownload size={30} />} title="No caches" body="Add one, then create a pull-through project that uses it." /> }}
          columns={[
            { title: "Name", render: (_, c) => <span className="font-medium">{c.name}</span> },
            { title: "Cache URL", render: (_, c) => <span className="code-pill">{c.url}</span> },
            { title: "Official images", render: (_, c) => (c.library ? <Badge tone="info" text="library/ prefix" outline dot={false} /> : <span className="text-muted">—</span>) },
            {
              title: "Used by",
              render: (_, c) =>
                c.projects?.length ? (
                  <span className="inline-flex flex-wrap gap-1">
                    {c.projects.map((p) => (
                      <span key={p} className="code-pill cursor-pointer hover:underline" onClick={() => navigate(`/projects/${p}`)}>
                        {p}
                      </span>
                    ))}
                  </span>
                ) : (
                  <span className="text-[13px] text-muted">No projects</span>
                ),
            },
            {
              title: "",
              align: "right",
              render: (_, c) => (
                <span className="inline-flex gap-1">
                  <Tooltip title="Edit">
                    <button className="btn-sharp btn-ghost btn-sm" onClick={() => setEditing(c)}>
                      <Pencil size={14} />
                    </button>
                  </Tooltip>
                  <Popconfirm
                    title={`Remove ${c.name}?`}
                    description={c.projects?.length ? "Projects still use it; remove them first." : "The cache container keeps its data until you delete it."}
                    okText="Remove"
                    okButtonProps={{ danger: true, disabled: !!c.projects?.length }}
                    onConfirm={() => save.mutate(caches.filter((x) => x.name !== c.name).map(strip))}
                  >
                    <button className="btn-sharp btn-ghost btn-sm" aria-label={`Remove ${c.name}`}>
                      <Trash2 size={14} />
                    </button>
                  </Popconfirm>
                </span>
              ),
            },
          ]}
        />
      </Section>
      <Section className="mt-6" title="Using a cache">
        <div className="p-5">
          <ol className="steps">
            <li>Run a Distribution container in proxy mode for the upstream (the add dialog shows one).</li>
            <li>Add it here with its internal URL.</li>
            <li>
              Create a project of type <strong>Pull-through cache</strong> that uses it, for example <code className="code-pill">hub</code>.
            </li>
            <li>
              Pull through it: <code className="code-pill">docker pull {settings.data?.system.registry_host ?? "registry"}/hub/redis:7</code>
            </li>
          </ol>
        </div>
      </Section>
      <CacheDrawer key={editing === "new" ? "new" : (editing?.name ?? "none")} cache={editing === "new" ? null : editing} open={editing !== null} onClose={() => setEditing(null)} all={caches} />
    </Page>
  );
}
