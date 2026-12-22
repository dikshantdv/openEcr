import { Form, Table } from "antd";
import { Facts, Section, SettingRow } from "../components/Bits";
import { Page, PageHeader } from "../components/PageHeader";
import { DurationInput, durationSeconds, SettingsForm } from "../components/Settings";
import type { AuthSettings } from "../lib/api";
import { useSettings } from "../lib/queries";

const ENV_ONLY = [
  ["GW_PUBLIC_URL", "How clients reach the registry; also the SSO redirect base"],
  ["GW_TOKEN_SECRET", "Signs registry tokens (32+ bytes)"],
  ["GW_INTERNAL_TOKEN", "Shared with Distribution notifications and scanners"],
  ["GW_UPSTREAM_URL", "Distribution, reachable only from the gateway"],
  ["GW_REGISTRY_CONFIG", "Distribution's config.yml; turns on garbage collection"],
  ["GW_DB_PATH", "The gateway's SQLite database"],
  ["GW_ADMIN_PASSWORD", "Creates the first admin user on an empty database"],
];

const between = (minS: number, maxS: number, msg: string) => (_: unknown, v: string) => {
  const s = durationSeconds(v) ?? 0;
  return s >= minS && s <= maxS ? Promise.resolve() : Promise.reject(new Error(msg));
};

export default function SystemPage() {
  const settings = useSettings();
  const s = settings.data;
  const sys = s?.system;
  return (
    <Page>
      <PageHeader title="System" subtitle="How this gateway is wired, and settings that apply to every sign-in." />
      <div className="grid grid-cols-1 gap-6 xl:grid-cols-2">
        <Section title="This gateway">
          {sys && (
            <Facts
              items={[
                { label: "Version", value: <span className="font-mono text-[12.5px]">{sys.version}</span> },
                { label: "Public URL", value: sys.public_url },
                { label: "Registry host", value: <span className="font-mono text-[12.5px]">{sys.registry_host}</span> },
                { label: "Distribution", value: <span className="font-mono text-[12.5px]">{sys.upstream_url}</span> },
                { label: "Storage", value: sys.storage_driver || <span className="text-muted">Unknown (GW_REGISTRY_CONFIG not set)</span> },
                { label: "Database", value: <span className="font-mono text-[12.5px]">{sys.db_path}</span> },
                { label: "Token service", value: <span className="font-mono text-[12.5px]">{sys.token_service}</span> },
              ]}
            />
          )}
        </Section>

        {s && (
          <SettingsForm<AuthSettings> section="auth" title="Sign-in lifetimes" initialValues={s.auth}>
            <SettingRow label="Web session" help="How long someone stays signed in to this UI. Applies to new sign-ins.">
              <Form.Item name="session_ttl" className="mb-0" rules={[{ validator: between(600, 30 * 86400, "Between 10 minutes and 30 days") }]}>
                <DurationInput />
              </Form.Item>
            </SettingRow>
            <SettingRow label="Registry token" help="Lifetime of the bearer tokens docker gets after login. Short tokens limit the damage of a leaked one; docker renews them on its own.">
              <Form.Item name="token_ttl" className="mb-0" rules={[{ validator: between(60, 3600, "Between 1 and 60 minutes") }]}>
                <DurationInput units={["m"]} />
              </Form.Item>
            </SettingRow>
          </SettingsForm>
        )}
      </div>

      <Section className="mt-6" title="Set with environment variables" subtitle="These need a restart, so they stay out of the UI. Everything else has a page in the sidebar.">
        <Table
          rowKey={(r) => r[0]}
          size="small"
          pagination={false}
          dataSource={ENV_ONLY}
          columns={[
            { title: "Variable", render: (_, r) => <span className="code-pill">{r[0]}</span> },
            { title: "What it does", render: (_, r) => <span className="text-[13px] text-muted">{r[1]}</span> },
          ]}
        />
      </Section>
    </Page>
  );
}
