import { Drawer, Form, Input, Modal, Popconfirm, Switch, Table, Tooltip } from "antd";
import { FolderKey, KeyRound, Plus, Search, Trash2, UserCog, Users } from "lucide-react";
import { useState } from "react";
import { Badge } from "../components/Badges";
import { CopyButton, EmptyState, Facts } from "../components/Bits";
import { KpiCard } from "../components/KpiCard";
import { Page, PageHeader } from "../components/PageHeader";
import { api, type User } from "../lib/api";
import { dateTime, shortDate, timeAgo, timeUntil } from "../lib/format";
import { useAct, useGet } from "../lib/queries";
import { roleLabel, type Access } from "../lib/roles";
import { useSession } from "../lib/session";
import { ProjectAccessEditor } from "../components/ProjectAccess";

type NewUser = { username: string; email: string; is_admin: boolean; access: Access };
type Issued = { user: User; temporary_password: string };

/** The temporary password, shown once, with a message ready to send to the person. */
function TempPassword({ issued, reset = false }: { issued: Issued; reset?: boolean }) {
  const until = issued.user.temp_password_until;
  const message = [
    reset ? `Your openEcr password was reset.` : `Your openEcr account is ready.`,
    ``,
    `Sign in: ${window.location.origin}`,
    `Username: ${issued.user.username}`,
    `Temporary password: ${issued.temporary_password}`,
    ``,
    `You'll choose your own password the first time you sign in${until ? `. This temporary one stops working on ${shortDate(until)}` : ""}.`,
  ].join("\n");
  return (
    <div className="space-y-4">
      <div className="-mx-5 -mt-4">
        <Facts
          items={[
            { label: "Username", value: <span className="code-pill">{issued.user.username}</span> },
            { label: "Expires", value: <span className="text-muted">{until ? `${shortDate(until)} (${timeUntil(until)})` : "—"}</span> },
          ]}
        />
      </div>
      <div>
        <div className="mb-1.5 text-[13px] font-medium text-ink">Temporary password</div>
        <div className="border border-solid border-line bg-surface-2">
          <div className="flex items-center justify-between gap-3 px-3 py-2.5">
            <code className="font-mono text-[15px] tracking-wide text-ink">{issued.temporary_password}</code>
            <CopyButton text={issued.temporary_password} />
          </div>
          <div className="border-0 border-t border-solid border-line-hair px-3 py-2 text-[12px] text-status-warning-fg">
            Shown once. Share it privately; they must replace it when they first sign in, and docker login refuses it until they do.
          </div>
        </div>
      </div>
      <div>
        <div className="mb-1.5 flex items-center justify-between">
          <span className="text-[13px] font-medium text-ink">Message to send</span>
          <CopyButton text={message} label="Copy message" />
        </div>
        <pre className="m-0 whitespace-pre-wrap border border-solid border-line bg-white px-3 py-2.5 font-mono text-[12px] leading-relaxed text-ink">{message}</pre>
      </div>
    </div>
  );
}

function UserDrawer({ open, onClose }: { open: boolean; onClose: () => void }) {
  const [form] = Form.useForm<NewUser>();
  const [issued, setIssued] = useState<Issued | null>(null);
  const close = () => {
    setIssued(null);
    onClose();
  };
  const create = useAct((v: Omit<NewUser, "access"> & Access) => api<Issued>("POST", "/users", v), { ok: (r) => `${r.user.username} added`, invalidate: [["users"]], onDone: setIssued });
  return (
    <Drawer
      open={open}
      onClose={close}
      width={500}
      title={issued ? `${issued.user.username} is ready to sign in` : "Add user"}
      destroyOnHidden
      footer={
        <div className="drawer-footer">
          {issued ? (
            <button className="btn-sharp btn-primary" onClick={close}>
              Done
            </button>
          ) : (
            <>
              <button className="btn-sharp btn-secondary" onClick={close}>
                Cancel
              </button>
              <button className="btn-sharp btn-brick" onClick={() => form.submit()} disabled={create.isPending}>
                {create.isPending ? "Adding…" : "Add user"}
              </button>
            </>
          )}
        </div>
      }
    >
      {issued ? (
        <TempPassword issued={issued} />
      ) : (
        <>
          <p className="mb-5 mt-0 text-[13px] text-muted">
            The registry creates a temporary password for you to share. They choose their own the first time they sign in. With single sign-on on, people get an account on first sign-in and don't need
            this.
          </p>
          <Form<NewUser> form={form} layout="vertical" requiredMark={false} initialValues={{ is_admin: false, access: { all_projects: "", projects: {} } }} onFinish={({ access, ...v }) => create.mutate({ ...v, ...access })}>
            <Form.Item name="username" label="Username" normalize={(v: string) => v?.toLowerCase()} rules={[{ required: true, message: "Choose a username" }]}>
              <Input autoFocus placeholder="asha" />
            </Form.Item>
            <Form.Item name="email" label="Email" rules={[{ type: "email", message: "Enter a valid email" }]}>
              <Input placeholder="asha@example.com" />
            </Form.Item>
            <Form.Item name="is_admin" label="System administrator" valuePropName="checked" extra="Administrators manage every project and all settings.">
              <Switch />
            </Form.Item>
            <Form.Item noStyle shouldUpdate={(a, b) => a.is_admin !== b.is_admin}>
              {({ getFieldValue }) =>
                !getFieldValue("is_admin") && (
                  <Form.Item name="access" label="Project access" extra="Users only see the projects they're added to. You can change this later.">
                    <ProjectAccessEditor />
                  </Form.Item>
                )
              }
            </Form.Item>
          </Form>
        </>
      )}
    </Drawer>
  );
}

function AccessDrawer({ user, onClose }: { user: User | null; onClose: () => void }) {
  const [value, setValue] = useState<Access>({ all_projects: "", projects: {} });
  const [loadedFor, setLoadedFor] = useState<number | null>(null);
  if (user && loadedFor !== user.id) {
    setLoadedFor(user.id);
    setValue({ all_projects: user.all_projects_role ?? "", projects: user.projects ?? {} });
  }
  const close = () => {
    setLoadedFor(null);
    onClose();
  };
  const save = useAct((v: Access) => api("PUT", `/users/${user!.id}/projects`, v), {
    ok: "Project access saved",
    invalidate: [["users"]],
    onDone: close,
  });
  return (
    <Drawer
      open={!!user}
      onClose={close}
      width={500}
      title={user ? `Project access for ${user.username}` : ""}
      destroyOnHidden
      footer={
        <div className="drawer-footer">
          <button className="btn-sharp btn-secondary" onClick={close}>
            Cancel
          </button>
          <button className="btn-sharp btn-brick" onClick={() => save.mutate(value)} disabled={save.isPending}>
            {save.isPending ? "Saving…" : "Save"}
          </button>
        </div>
      }
    >
      {user?.is_admin ? (
        <p className="mt-0 text-[13px] text-muted">{user.username} is a system administrator and can use every project. Roles below only matter if you remove their administrator role.</p>
      ) : (
        <p className="mt-0 text-[13px] text-muted">{user?.username} only sees the projects you give them here. Changes apply at their next request; no need to sign in again.</p>
      )}
      <div className="mt-4">
        <ProjectAccessEditor value={value} onChange={setValue} />
      </div>
    </Drawer>
  );
}

function ResetModal({ issued, onClose }: { issued: Issued | null; onClose: () => void }) {
  return (
    <Modal
      open={!!issued}
      onCancel={onClose}
      title={issued ? `New temporary password for ${issued.user.username}` : ""}
      footer={
        <button className="btn-sharp btn-primary" onClick={onClose}>
          Done
        </button>
      }
      width={520}
      destroyOnHidden
    >
      {issued && <TempPassword issued={issued} reset />}
    </Modal>
  );
}

export default function UsersPage() {
  const { me } = useSession();
  const users = useGet<User[]>(["users"], "/users");
  const [adding, setAdding] = useState(false);
  const [issued, setIssued] = useState<Issued | null>(null);
  const [access, setAccess] = useState<User | null>(null);
  const reset = useAct((u: User) => api<Issued>("POST", `/users/${u.id}/password`), { invalidate: [["users"]], onDone: setIssued });
  const [search, setSearch] = useState("");
  const flags = useAct((v: { u: User; is_admin?: boolean; disabled?: boolean }) => api("PUT", `/users/${v.u.id}`, { is_admin: v.is_admin ?? v.u.is_admin, disabled: v.disabled ?? v.u.disabled }), {
    ok: "User updated",
    invalidate: [["users"]],
  });
  const del = useAct((u: User) => api("DELETE", `/users/${u.id}`), { ok: (_, u) => `${u.username} deleted`, invalidate: [["users"]] });
  const all = users.data ?? [];
  const rows = all.filter((u) => (u.username + u.email).toLowerCase().includes(search.trim().toLowerCase()));
  return (
    <Page>
      <PageHeader
        title="Users"
        subtitle="People who sign in to the web UI and use docker login. Project access comes from project membership."
        actions={
          <button className="btn-sharp btn-brick" onClick={() => setAdding(true)}>
            <Plus size={15} /> Add user
          </button>
        }
      />
      <div className="mb-6 grid grid-cols-1 gap-4 md:grid-cols-3">
        <KpiCard headline label="Users" value={users.isLoading ? "…" : all.filter((u) => !u.disabled).length} caption={`${all.filter((u) => u.disabled).length} disabled`} />
        <KpiCard label="Administrators" value={users.isLoading ? "…" : all.filter((u) => u.is_admin).length} caption="Manage everything" />
        <KpiCard label="Single sign-on" value={users.isLoading ? "…" : all.filter((u) => u.oidc).length} caption="Accounts linked to your identity provider" />
      </div>
      <div className="mb-4">
        <Input
          allowClear
          prefix={<Search size={14} className="text-muted" />}
          placeholder="Search by name or email"
          value={search}
          onChange={(e) => setSearch(e.target.value)}
          className="sm:max-w-[320px]"
        />
      </div>
      <div className="surface-card">
        <Table<User>
          rowKey="id"
          size="middle"
          loading={users.isLoading}
          dataSource={rows}
          pagination={{ pageSize: 50, hideOnSinglePage: true }}
          scroll={{ x: "max-content" }}
          rowClassName={(u) => (u.disabled ? "row-dim" : "")}
          locale={{ emptyText: <EmptyState icon={<Users size={30} />} title="Nobody matches" /> }}
          columns={[
            {
              title: "Name",
              render: (_, u) => (
                <div className="flex items-center gap-3">
                  <span className="flex h-8 w-8 flex-shrink-0 items-center justify-center rounded-full bg-surface-2 font-grotesk text-[13px] font-semibold">{u.username[0].toUpperCase()}</span>
                  <div className="min-w-0">
                    <div className="text-[13px] font-medium">
                      {u.username}
                      {u.id === me.user.id && <span className="ml-1.5 text-muted">(you)</span>}
                    </div>
                    <div className="text-[12px] text-muted">{u.email || "No email"}</div>
                  </div>
                </div>
              ),
            },
            {
              title: "Signs in with",
              render: (_, u) => (
                <span className="inline-flex flex-wrap gap-1">
                  {u.must_change_password ? (
                    <Tooltip title={u.temp_password_until && `Not changed yet · expires ${dateTime(u.temp_password_until)}`}>
                      <span>
                        <Badge
                          tone={u.temp_password_until && new Date(u.temp_password_until) < new Date() ? "danger" : "warning"}
                          text={u.temp_password_until && new Date(u.temp_password_until) < new Date() ? "Temporary password expired" : "Temporary password"}
                          outline
                          dot={false}
                        />
                      </span>
                    </Tooltip>
                  ) : (
                    u.has_password && <Badge tone="neutral" text="Password" outline dot={false} />
                  )}
                  {u.oidc && <Badge tone="info" text="SSO" outline dot={false} />}
                  {u.has_cli_secret && <Badge tone="neutral" text="CLI secret" outline dot={false} />}
                </span>
              ),
            },
            {
              title: "Projects",
              render: (_, u) => {
                if (u.is_admin) return <span className="text-[13px] text-muted">All, as administrator</span>;
                const entries = Object.entries(u.projects ?? {}).sort(([a], [b]) => a.localeCompare(b));
                const all = u.all_projects_role;
                return (
                  <button type="button" className="group flex cursor-pointer flex-wrap items-center gap-1.5 border-0 bg-transparent p-0 text-left" onClick={() => setAccess(u)}>
                    {all && <span className="code-pill">all projects · {roleLabel(all).toLowerCase()}</span>}
                    {entries.length === 0 && !all ? (
                      <span className="text-[13px] text-status-warning-fg underline decoration-dotted underline-offset-4">None, add to a project</span>
                    ) : (
                      <>
                        {entries.slice(0, 3).map(([p, r]) => (
                          <span key={p} className="code-pill">
                            {p} · {roleLabel(r).toLowerCase()}
                          </span>
                        ))}
                        {entries.length > 3 && <span className="text-[12px] text-muted">+{entries.length - 3} more</span>}
                      </>
                    )}
                  </button>
                );
              },
            },
            {
              title: "Admin",
              render: (_, u) => (
                <Tooltip title={u.id === me.user.id ? "You can't change your own role" : undefined}>
                  <Switch size="small" checked={u.is_admin} disabled={u.id === me.user.id} onChange={(v) => flags.mutate({ u, is_admin: v })} />
                </Tooltip>
              ),
            },
            { title: "Status", render: (_, u) => (u.disabled ? <Badge tone="neutral" text="Disabled" outline /> : <Badge tone="success" text="Active" />) },
            {
              title: "Last sign-in",
              render: (_, u) => (
                <Tooltip title={dateTime(u.last_login_at)}>
                  <span className="text-[13px] text-muted tnum">{timeAgo(u.last_login_at)}</span>
                </Tooltip>
              ),
            },
            {
              title: "",
              align: "right",
              render: (_, u) =>
                u.id !== me.user.id && (
                  <span className="inline-flex gap-1">
                    {!(u.oidc && !u.has_password) && (
                      <Popconfirm
                        title={`Reset ${u.username}'s password?`}
                        description={<span className="block max-w-[260px]">They get a new temporary password, are signed out everywhere, and their CLI secret stops working.</span>}
                        okText="Reset"
                        onConfirm={() => reset.mutate(u)}
                      >
                        <button className="btn-sharp btn-ghost btn-sm" title="Reset password" aria-label={`Reset ${u.username}'s password`}>
                          <KeyRound size={14} />
                        </button>
                      </Popconfirm>
                    )}
                    <Tooltip title="Project access">
                      <button className="btn-sharp btn-ghost btn-sm" aria-label={`Project access for ${u.username}`} onClick={() => setAccess(u)}>
                        <FolderKey size={14} />
                      </button>
                    </Tooltip>
                    <Tooltip title={u.disabled ? "Enable" : "Disable"}>
                      <button className="btn-sharp btn-ghost btn-sm" onClick={() => flags.mutate({ u, disabled: !u.disabled })}>
                        <UserCog size={14} />
                      </button>
                    </Tooltip>
                    <Popconfirm
                      title={`Delete ${u.username}?`}
                      description="Their sessions and CLI secret stop working."
                      okText="Delete"
                      okButtonProps={{ danger: true }}
                      onConfirm={() => del.mutate(u)}
                    >
                      <button className="btn-sharp btn-ghost btn-sm" aria-label={`Delete ${u.username}`}>
                        <Trash2 size={14} />
                      </button>
                    </Popconfirm>
                  </span>
                ),
            },
          ]}
        />
      </div>
      <UserDrawer open={adding} onClose={() => setAdding(false)} />
      <ResetModal issued={issued} onClose={() => setIssued(null)} />
      <AccessDrawer user={access} onClose={() => setAccess(null)} />
    </Page>
  );
}
