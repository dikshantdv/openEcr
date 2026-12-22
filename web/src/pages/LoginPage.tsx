import { useQueryClient } from "@tanstack/react-query";
import { Alert, Form, Input } from "antd";
import { KeyRound } from "lucide-react";
import { useState } from "react";
import { Logo } from "../app/Shell";
import { api, errorText, get, rememberTempPassword, setCSRF, type AppConfig, type Me } from "../lib/api";

const valueProps = [
  "Retention by tag regex, with a dry run before anything is deleted",
  "Garbage collection that never takes the registry offline",
  "Trivy scans, signature checks and pull-through caches built in",
];

export default function LoginPage({ config }: { config: AppConfig }) {
  const client = useQueryClient();
  const [error, setError] = useState<string | null>(new URLSearchParams(location.search).get("error"));
  const [busy, setBusy] = useState(false);

  const submit = async (values: { username: string; password: string }) => {
    setBusy(true);
    setError(null);
    try {
      const r = await api<{ csrf: string; user: { must_change_password: boolean } }>("POST", "/login", values);
      setCSRF(r.csrf);
      if (r.user.must_change_password) rememberTempPassword(values.password);
      client.setQueryData(["me"], await get<Me>("/me"));
    } catch (err) {
      setError(errorText(err));
    } finally {
      setBusy(false);
    }
  };

  return (
    <div className="flex min-h-screen bg-canvas">
      <div className="relative hidden flex-col justify-between overflow-hidden bg-navy p-12 text-white lg:flex lg:w-[44%] xl:w-[40%]">
        <div aria-hidden className="pointer-events-none absolute inset-0" style={{ background: "radial-gradient(900px circle at 15% -10%, rgba(192,68,62,0.18), transparent 45%)" }} />
        <div className="relative flex items-center gap-2 font-grotesk text-xl font-bold tracking-tight">
          <Logo /> openEcr
        </div>

        <div className="relative max-w-md">
          <span className="mb-6 block h-0.5 w-10 bg-brick" />
          <h2 className="m-0 font-display text-[42px] font-semibold leading-[1.08]">Every image, kept on purpose.</h2>
          <p className="mt-4 text-[15px] leading-relaxed text-navy-200">A container registry for your own servers: the features of ECR and Harbor in a fraction of the memory.</p>
          <ul className="mt-8 space-y-3 p-0" style={{ listStyle: "none" }}>
            {valueProps.map((v) => (
              <li key={v} className="flex items-start gap-3">
                <span className="mt-1.5 h-1.5 w-1.5 flex-shrink-0 rounded-full bg-brick" />
                <span className="text-[14px] text-navy-200">{v}</span>
              </li>
            ))}
          </ul>
        </div>

        <div className="relative font-grotesk text-xs tracking-wide text-navy-200">
          © {new Date().getFullYear()} openEcr · {config.registry_host}
        </div>
      </div>

      <div className="flex flex-1 items-center justify-center p-6">
        <div className="anim-fade w-full max-w-[400px]">
          <div className="mb-8 text-center lg:hidden">
            <div className="font-grotesk text-2xl font-bold tracking-tight text-ink">openEcr</div>
            <p className="mt-0.5 font-display text-[16px] italic text-muted">Every image, kept on purpose.</p>
          </div>

          <div className="mb-7">
            <h1 className="m-0 font-grotesk text-[24px] font-semibold leading-tight text-ink">Welcome back</h1>
            <p className="mt-1 text-sm text-muted">Sign in to {config.registry_host}</p>
          </div>

          {error && <Alert type="error" showIcon message={error} className="mb-5" />}

          <Form layout="vertical" requiredMark={false} onFinish={submit} disabled={busy}>
            <Form.Item name="username" label="Username" rules={[{ required: true, message: "Enter your username" }]}>
              <Input autoComplete="username" autoFocus />
            </Form.Item>
            <Form.Item name="password" label="Password" rules={[{ required: true, message: "Enter your password" }]}>
              <Input.Password autoComplete="current-password" />
            </Form.Item>
            <Form.Item className="mb-0 mt-2">
              <button type="submit" className="btn-sharp btn-brick w-full" style={{ height: 42 }} disabled={busy}>
                {busy ? "One moment…" : "Sign in"}
              </button>
            </Form.Item>
          </Form>

          {config.oidc_enabled && (
            <>
              <div className="my-5 flex items-center gap-3 text-[12px] text-muted">
                <span className="h-px flex-1 bg-line" />
                or
                <span className="h-px flex-1 bg-line" />
              </div>
              <a href="/api/v1/auth/oidc/login" className="btn-sharp btn-secondary w-full no-underline" style={{ height: 42 }}>
                <KeyRound size={15} /> {config.oidc_label || "Sign in with single sign-on"}
              </a>
            </>
          )}
        </div>
      </div>
    </div>
  );
}
