import { Form, Input } from "antd";
import { KeyRound } from "lucide-react";
import { useState } from "react";
import { RoleBadge } from "../components/Badges";
import { CodeSlab, Facts, OneTimeSecret, Section } from "../components/Bits";
import { Page, PageHeader } from "../components/PageHeader";
import { api } from "../lib/api";
import { useAct } from "../lib/queries";
import { useSession } from "../lib/session";

export default function AccountPage() {
  const { me, config, refreshMe } = useSession();
  const [secret, setSecret] = useState("");
  const [form] = Form.useForm<{ current: string; new: string }>();
  const newSecret = useAct(() => api<{ secret: string }>("POST", "/me/cli-secret"), { onDone: (r) => (setSecret(r.secret), refreshMe()) });
  const changePw = useAct((v: { current: string; new: string }) => api("POST", "/me/password", v), { ok: "Password changed", onDone: () => form.resetFields() });
  const roles = Object.entries(me.roles ?? {});
  const u = me.user;
  return (
    <Page>
      <PageHeader eyebrow="Your account" title={u.username} subtitle={u.is_admin ? "System administrator" : "Member"} />
      <div className="grid grid-cols-1 gap-6 xl:grid-cols-2">
        <Section title="Profile">
          <Facts
            items={[
              { label: "Email", value: u.email || <span className="text-muted">None</span> },
              { label: "Signs in with", value: [u.has_password && "password", u.oidc && "single sign-on"].filter(Boolean).join(" and ") || "—" },
              {
                label: "Projects",
                value: roles.length ? (
                  <span className="flex flex-wrap gap-2">
                    {roles.map(([p, r]) => (
                      <span key={p} className="inline-flex items-center gap-1.5">
                        <span className="code-pill">{p}</span>
                        <RoleBadge role={r} />
                      </span>
                    ))}
                  </span>
                ) : (
                  <span className="text-muted">{u.is_admin ? "All, as an administrator" : "None yet"}</span>
                ),
              },
            ]}
          />
        </Section>

        <Section title="Docker CLI secret" subtitle="Use it instead of your password for docker login">
          <div className="space-y-4 p-5">
            <p className="m-0 text-[13px] text-muted">
              {u.oidc && "You sign in with SSO, so docker login needs this. "}Creating a new one replaces the old one at once.
            </p>
            {secret ? (
              <>
                <OneTimeSecret value={secret} />
                <CodeSlab code={`echo "$CLI_SECRET" | docker login ${config.registry_host} -u ${u.username} --password-stdin`} />
              </>
            ) : (
              <button className="btn-sharp btn-primary" onClick={() => newSecret.mutate()} disabled={newSecret.isPending}>
                <KeyRound size={15} /> {u.has_cli_secret ? "Replace CLI secret" : "Create CLI secret"}
              </button>
            )}
          </div>
        </Section>

        <Section title={u.has_password ? "Change password" : "Set a password"}>
          <Form form={form} layout="vertical" requiredMark={false} className="p-5" onFinish={(v) => changePw.mutate(v)}>
            {u.has_password && (
              <Form.Item name="current" label="Current password" rules={[{ required: true, message: "Enter your current password" }]}>
                <Input.Password autoComplete="current-password" />
              </Form.Item>
            )}
            <Form.Item name="new" label="New password" rules={[{ required: true, min: 12, message: "At least 12 characters" }]}>
              <Input.Password autoComplete="new-password" />
            </Form.Item>
            <button type="submit" className="btn-sharp btn-brick" disabled={changePw.isPending}>
              {changePw.isPending ? "Saving…" : "Change password"}
            </button>
          </Form>
        </Section>
      </div>
    </Page>
  );
}
