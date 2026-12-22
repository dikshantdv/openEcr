import { Form, Switch } from "antd";
import { useNavigate } from "react-router-dom";
import { Badge } from "../components/Badges";
import { CodeSlab, Facts, Section, SettingRow } from "../components/Bits";
import { KpiCard } from "../components/KpiCard";
import { Page, PageHeader } from "../components/PageHeader";
import { SettingsForm } from "../components/Settings";
import { dateTime, timeAgo } from "../lib/format";
import { useOverview, useProjects, useSettings } from "../lib/queries";

export default function ScanningPage() {
  const navigate = useNavigate();
  const settings = useSettings();
  const overview = useOverview();
  const projects = useProjects();
  const s = settings.data;
  const st = overview.data?.stats;
  const seen = s?.status.scanner_last_seen;
  const online = !!seen && Date.now() - new Date(seen).getTime() < 2 * 60_000;
  const policies = (projects.data ?? []).filter((p) => p.block_severity || p.block_unscanned);

  return (
    <Page>
      <PageHeader title="Vulnerability scanning" subtitle="Trivy scans images in the background. Projects can then refuse pulls of vulnerable or unscanned images." />
      <div className="mb-6 grid grid-cols-2 gap-4 lg:grid-cols-4">
        <KpiCard
          headline
          label="Scanner"
          value={!s ? "…" : online ? "Online" : seen ? "Quiet" : "Not seen"}
          tone={online ? "success" : seen ? "warning" : "danger"}
          caption={seen ? `Last asked for work ${timeAgo(seen)}` : "No scanner has connected since the gateway started"}
        />
        <KpiCard label="Queue" value={s?.status.scan_queue ?? "…"} caption={`${s?.status.scan_failed ?? 0} failed scans`} tone={s?.status.scan_failed ? "warning" : "ink"} />
        <KpiCard label="Critical findings" value={st?.scan_critical ?? "…"} tone={st?.scan_critical ? "danger" : "ink"} caption={`${st?.scan_high ?? 0} more images with high`} />
        <KpiCard label="Not scanned" value={st?.unscanned ?? "…"} caption={`${st?.scan_clean ?? 0} tagged images clean`} />
      </div>

      <div className="grid grid-cols-1 gap-6 xl:grid-cols-[minmax(0,1.3fr)_minmax(0,1fr)]">
        {s && (
          <SettingsForm<{ scan_on_push: boolean }> section="scanning" title="When to scan" initialValues={s.scanning}>
            <SettingRow label="Scan on push" help="Queue a scan for every new image. Signatures, SBOMs and other attachments are skipped. You can always scan a tag by hand from its repository page.">
              <Form.Item name="scan_on_push" valuePropName="checked" noStyle>
                <Switch />
              </Form.Item>
            </SettingRow>
          </SettingsForm>
        )}

        <Section title="Pull policies" subtitle="Set per project, under Policies & quota">
          {policies.length === 0 ? (
            <p className="m-0 px-5 py-4 text-[13px] text-muted">No project blocks pulls yet.</p>
          ) : (
            <ul className="m-0 p-0" style={{ listStyle: "none" }}>
              {policies.map((p) => (
                <li
                  key={p.id}
                  className="flex cursor-pointer items-center justify-between gap-3 border-0 border-b border-solid border-line-hair px-5 py-3 last:border-b-0 hover:bg-surface-2"
                  onClick={() => navigate(`/projects/${p.name}/settings`)}
                >
                  <span className="font-medium">{p.name}</span>
                  <span className="inline-flex gap-1">
                    {p.block_severity && <Badge tone="warning" text={`Blocks ${p.block_severity.toLowerCase()}+`} outline />}
                    {p.block_unscanned && <Badge tone="neutral" text="Scan required" outline />}
                  </span>
                </li>
              ))}
            </ul>
          )}
        </Section>
      </div>

      <Section className="mt-6" title="Running the scanner" subtitle="A separate worker with Trivy; it never needs a public address">
        <div className="grid grid-cols-1 gap-6 p-5 lg:grid-cols-2">
          <div>
            <p className="mt-0 text-[13px] text-muted">
              The <code className="code-pill">scanner</code> image polls the gateway's internal port for work, pulls the image straight from Distribution and reports findings back. Run one
              next to the gateway; more workers scan in parallel.
            </p>
            <Facts
              items={[
                { label: "Last seen", value: seen ? dateTime(seen) : "Never" },
                { label: "Image", value: <span className="font-mono text-[12px]">openecr-scanner (Dockerfile target "scanner")</span> },
                { label: "Database", value: <span className="text-muted">Trivy keeps its vulnerability database in a volume and refreshes it daily.</span> },
              ]}
            />
          </div>
          <CodeSlab
            code={`scanner:
  image: ghcr.io/dikshantdv/openecr-scanner:latest
  restart: unless-stopped
  environment:
    GW_INTERNAL_TOKEN: \${GW_INTERNAL_TOKEN}
    GW_GATEWAY_INTERNAL_URL: http://gateway:8081
    GW_SCANNER_REGISTRY: registry:5000
  volumes:
    - trivy-cache:/cache`}
          />
        </div>
      </Section>
    </Page>
  );
}
