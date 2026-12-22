import { useQueryClient } from "@tanstack/react-query";
import { Alert, Form, Input } from "antd";
import { LogOut, ShieldCheck } from "lucide-react";
import { useState } from "react";
import { Logo } from "../app/Shell";
import { api, errorText, get, takeTempPassword, type AppConfig, type Me } from "../lib/api";
import { shortDate } from "../lib/format";

type Values = { current?: string; new: string; confirm: string };

/** Shown instead of the app while the user signs in with a temporary password. */
export default function ChangePasswordPage({ me, config, signOut }: { me: Me; config: AppConfig; signOut: () => void }) {
  const client = useQueryClient();
  const [typed] = useState(takeTempPassword);
  const [error, setError] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);

  const submit = async (v: Values) => {
    setBusy(true);
    setError(null);
    try {
      await api("POST", "/me/password", { current: typed || v.current, new: v.new });
      client.setQueryData(["me"], await get<Me>("/me"));
    } catch (err) {
      setError(errorText(err));
    } finally {
      setBusy(false);
    }
  };

  return (
    <div className="flex min-h-screen flex-col bg-canvas">
      <header className="flex items-center justify-between border-0 border-b border-solid border-line bg-white px-6 py-3">
        <span className="flex items-center gap-2 font-grotesk text-[15px] font-bold tracking-tight text-ink">
          <Logo /> openEcr
        </span>
        <button className="btn-sharp btn-ghost btn-sm" onClick={signOut}>
          <LogOut size={14} /> Sign out
        </button>
      </header>
      <div className="flex flex-1 items-center justify-center p-6">
        <div className="anim-fade w-full max-w-[420px]">
          <span className="mb-5 flex h-11 w-11 items-center justify-center bg-navy text-white">
            <ShieldCheck size={20} />
          </span>
          <span className="eyebrow">Welcome, {me.user.username}</span>
          <h1 className="m-0 mt-1 font-grotesk text-[24px] font-semibold leading-tight text-ink">Choose your password</h1>
          <p className="mt-2 text-sm leading-relaxed text-muted">
            You signed in with a temporary password. Pick one only you know to continue to {config.registry_host}; you'll use it for the web UI and <code className="code-pill">docker login</code>.
            {me.user.temp_password_until && <> The temporary one stops working on {shortDate(me.user.temp_password_until)}.</>}
          </p>

          {error && <Alert type="error" showIcon message={error} className="mb-5 mt-4" />}

          <Form<Values> layout="vertical" requiredMark={false} onFinish={submit} disabled={busy} className="mt-6">
            <input type="text" name="username" autoComplete="username" value={me.user.username} readOnly hidden />
            {!typed && (
              <Form.Item name="current" label="Temporary password" rules={[{ required: true, message: "Enter the temporary password you were given" }]}>
                <Input.Password autoComplete="current-password" autoFocus />
              </Form.Item>
            )}
            <Form.Item name="new" label="New password" extra="At least 12 characters." rules={[{ required: true, min: 12, message: "At least 12 characters" }]}>
              <Input.Password autoComplete="new-password" autoFocus={!!typed} />
            </Form.Item>
            <Form.Item
              name="confirm"
              label="Repeat new password"
              dependencies={["new"]}
              rules={[
                { required: true, message: "Repeat the new password" },
                ({ getFieldValue }) => ({
                  validator: (_, v) => (!v || v === getFieldValue("new") ? Promise.resolve() : Promise.reject(new Error("The passwords don't match"))),
                }),
              ]}
            >
              <Input.Password autoComplete="new-password" />
            </Form.Item>
            <button type="submit" className="btn-sharp btn-brick mt-2 w-full" style={{ height: 42 }} disabled={busy}>
              {busy ? "Saving…" : "Save and continue"}
            </button>
          </Form>
        </div>
      </div>
    </div>
  );
}
