import { Alert, Form, Input, Select, Switch } from "antd";
import { PlugZap } from "lucide-react";
import { useState } from "react";
import { OnOffBadge } from "../components/Badges";
import { CopyButton, Facts, Section, SettingRow } from "../components/Bits";
import { Page, PageHeader } from "../components/PageHeader";
import { SettingsForm } from "../components/Settings";
import { api, type OIDCSettings } from "../lib/api";
import { useAct, useSettings } from "../lib/queries";
import { httpUrl } from "../lib/forms";

type Values = { enabled: boolean; issuer: string; client_id: string; client_secret?: string; admin_emails: string[]; button_label: string };
type TestResult = { ok: boolean; error?: string; issuer?: string; authorization_endpoint?: string; token_endpoint?: string };

const PROVIDERS = [
  { label: "Google", value: <span>Issuer <code className="code-pill">https://accounts.google.com</code>; create an OAuth client of type "Web application".</span> },
  { label: "Microsoft Entra", value: <span>Issuer <code className="code-pill">https://login.microsoftonline.com/&lt;tenant&gt;/v2.0</code></span> },
  { label: "Keycloak", value: <span>Issuer <code className="code-pill">https://&lt;host&gt;/realms/&lt;realm&gt;</code>; a confidential client.</span> },
  { label: "Authentik", value: <span>Issuer <code className="code-pill">https://&lt;host&gt;/application/o/&lt;slug&gt;/</code></span> },
];

export default function SSOPage() {
  const settings = useSettings();
  const o: OIDCSettings | undefined = settings.data?.oidc;
  const [test, setTest] = useState<TestResult | null>(null);
  const [issuerDraft, setIssuerDraft] = useState<string | null>(null);
  const check = useAct((issuer: string) => api<TestResult>("POST", "/settings/oidc/test", { issuer }), { onDone: (r) => setTest(r) });

  return (
    <Page>
      <PageHeader
        title="Single sign-on"
        subtitle="Let people sign in with your identity provider over OpenID Connect. Accounts are created on first sign-in."
        actions={o && <OnOffBadge on={o.enabled} onText="Sign-in button shown" offText="Off" />}
      />
      <div className="grid grid-cols-1 gap-6 xl:grid-cols-[minmax(0,1.5fr)_minmax(0,1fr)]">
        {o && (
          <SettingsForm<Values>
            section="oidc"
            title="OpenID Connect"
            subtitle="Changes apply to the next sign-in, no restart needed"
            initialValues={{ enabled: o.enabled, issuer: o.issuer, client_id: o.client_id, client_secret: "", admin_emails: o.admin_emails, button_label: o.button_label }}
            toBody={(v) => {
              const { client_secret, ...rest } = v;
              return client_secret ? { ...rest, client_secret } : rest;
            }}
            extraActions={
              <button type="button" className="btn-sharp btn-secondary btn-sm mr-auto" onClick={() => check.mutate(issuerDraft ?? o.issuer)} disabled={check.isPending}>
                <PlugZap size={14} /> {check.isPending ? "Checking…" : "Test connection"}
              </button>
            }
          >
            <SettingRow label="Enable single sign-on" help="Shows the sign-in button on the login page. Password sign-in keeps working for existing users.">
              <Form.Item name="enabled" valuePropName="checked" noStyle>
                <Switch />
              </Form.Item>
            </SettingRow>
            <SettingRow label="Issuer URL" help="The provider's base URL; /.well-known/openid-configuration is read from it.">
              <Form.Item name="issuer" className="mb-0" rules={[httpUrl()]}>
                <Input placeholder="https://accounts.google.com" onChange={(e) => setIssuerDraft(e.target.value)} />
              </Form.Item>
            </SettingRow>
            <SettingRow label="Client ID">
              <Form.Item name="client_id" className="mb-0">
                <Input placeholder="registry" />
              </Form.Item>
            </SettingRow>
            <SettingRow label="Client secret" help={o.client_secret_set ? "A secret is saved. Leave empty to keep it." : "Stored on the gateway; never shown again."}>
              <Form.Item name="client_secret" className="mb-0">
                <Input.Password placeholder={o.client_secret_set ? "•••••••• (saved)" : "Paste the client secret"} autoComplete="new-password" />
              </Form.Item>
            </SettingRow>
            <SettingRow label="Administrators" help="People who sign in with a verified email on this list become system administrators.">
              <Form.Item name="admin_emails" className="mb-0">
                <Select mode="tags" tokenSeparators={[",", " "]} placeholder="ops@example.com" open={false} suffixIcon={null} />
              </Form.Item>
            </SettingRow>
            <SettingRow label="Button text">
              <Form.Item name="button_label" className="mb-0">
                <Input placeholder="Sign in with single sign-on" />
              </Form.Item>
            </SettingRow>
          </SettingsForm>
        )}

        <div className="space-y-6">
          {test && (
            <Alert
              type={test.ok ? "success" : "error"}
              showIcon
              closable
              onClose={() => setTest(null)}
              message={test.ok ? "The provider answered" : "Couldn't reach the provider"}
              description={test.ok ? <span className="break-all text-[12.5px]">Sign-in goes to {test.authorization_endpoint}</span> : <span className="break-all text-[12.5px]">{test.error}</span>}
            />
          )}
          <Section title="Redirect URL" subtitle="Register this in your identity provider">
            {o && (
              <div className="flex items-center justify-between gap-3 px-5 py-4">
                <code className="min-w-0 break-all font-mono text-[12.5px]">{o.redirect_url}</code>
                <CopyButton text={o.redirect_url} />
              </div>
            )}
          </Section>
          <Section title="Common providers">
            <Facts items={PROVIDERS} />
          </Section>
          <Section title="Docker CLI">
            <p className="m-0 px-5 py-4 text-[13px] text-muted">
              People who sign in with SSO have no password, so <code className="code-pill">docker login</code> uses a CLI secret they create under their account.
            </p>
          </Section>
        </div>
      </div>
    </Page>
  );
}
