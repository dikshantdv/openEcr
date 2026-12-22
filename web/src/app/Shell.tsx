import { Avatar, Drawer, Spin } from "antd";
import { LogOut, Menu as MenuIcon, Terminal, UserRound } from "lucide-react";
import { Suspense, useState } from "react";
import { Outlet, useLocation, useNavigate } from "react-router-dom";
import { CodeSlab } from "../components/Bits";
import { NavItem } from "../components/NavItem";
import { useSession } from "../lib/session";
import { GROUPS, isActive, ROUTES } from "./routes";

export function Logo({ size = 22 }: { size?: number }) {
  return (
    <svg width={size} height={size} viewBox="0 0 32 32" aria-hidden>
      <path d="M6 10l10-5 10 5v12l-10 5-10-5z" fill="none" stroke="#C0443E" strokeWidth="2.6" strokeLinejoin="miter" />
      <path d="M6 10l10 5 10-5M16 15v12" fill="none" stroke="#EEEFF5" strokeWidth="1.8" />
    </svg>
  );
}

function Brand() {
  const { config } = useSession();
  return (
    <div className="flex h-14 items-center gap-3 border-0 border-b border-solid border-navy-700 px-5">
      <Logo />
      <span className="min-w-0 flex-1">
        <span className="block truncate font-grotesk text-[14px] font-bold tracking-tight text-white">openEcr</span>
        <span className="block truncate text-[11px] text-navy-200">{config.registry_host}</span>
      </span>
    </div>
  );
}

function ConnectDrawer({ open, onClose }: { open: boolean; onClose: () => void }) {
  const { me, config } = useSession();
  const navigate = useNavigate();
  const host = config.registry_host;
  return (
    <Drawer open={open} onClose={onClose} width={560} title="Push and pull images">
      <p className="mt-0 text-[13px] text-muted">
        Sign in with your username and password, or with a CLI secret. People who sign in with single sign-on need a CLI secret, since they have no
        password.
      </p>
      <CodeSlab code={`docker login ${host} -u ${me.user.username}`} />
      <p className="mb-2 mt-6 eyebrow">Push</p>
      <CodeSlab code={`docker tag myapp:latest ${host}/<project>/myapp:v1\ndocker push ${host}/<project>/myapp:v1`} />
      <p className="mb-2 mt-6 eyebrow">Kubernetes pull secret</p>
      <CodeSlab code={`kubectl create secret docker-registry regcred \\\n  --docker-server=${host} \\\n  --docker-username=<robot name> \\\n  --docker-password=<robot secret>`} />
      <p className="mt-4 text-[13px] text-muted">For CI and clusters, use a robot account with only the permissions it needs.</p>
      <div className="mt-6 flex gap-2">
        <button
          className="btn-sharp btn-secondary"
          onClick={() => {
            onClose();
            navigate("/account");
          }}
        >
          Create a CLI secret
        </button>
        {me.user.is_admin && (
          <button
            className="btn-sharp btn-secondary"
            onClick={() => {
              onClose();
              navigate("/robots");
            }}
          >
            Robot accounts
          </button>
        )}
      </div>
    </Drawer>
  );
}

export default function Shell() {
  const { me, config, signOut } = useSession();
  const location = useLocation();
  const navigate = useNavigate();
  const [mobileOpen, setMobileOpen] = useState(false);
  const [connect, setConnect] = useState(false);

  const visible = ROUTES.filter((r) => r.label && (!r.admin || me.user.is_admin));
  const current = ROUTES.find((r) => r.label && isActive(r, location.pathname));
  const title = location.pathname === "/account" ? "Your account" : (current?.label ?? "Registry");

  const nav = (after?: () => void) => (
    <div className="flex-1 overflow-y-auto px-3 py-5">
      {GROUPS.map((group) => {
        const items = visible.filter((r) => r.group === group);
        if (!items.length) return null;
        return (
          <div key={group} className="mb-5">
            <p className="mb-2 px-4 font-grotesk text-[10px] font-semibold uppercase tracking-[0.16em] text-navy-500">{group}</p>
            <ul className="m-0 p-0">
              {items.map((r) => {
                const Icon = r.icon!;
                return (
                  <NavItem
                    key={r.path}
                    icon={<Icon size={17} strokeWidth={1.8} />}
                    label={r.label!}
                    active={isActive(r, location.pathname)}
                    onClick={() => {
                      navigate(r.path);
                      after?.();
                    }}
                  />
                );
              })}
            </ul>
          </div>
        );
      })}
    </div>
  );

  const footer = (after?: () => void) => (
    <div className="border-0 border-t border-solid border-navy-700 p-4">
      <div
        className="flex cursor-pointer items-center gap-3 rounded-md p-1 transition-colors hover:bg-navy-800"
        onClick={() => {
          navigate("/account");
          after?.();
        }}
      >
        <Avatar size={32} style={{ backgroundColor: "#3A4078", fontFamily: "var(--font-grotesk)" }}>
          {me.user.username.slice(0, 1).toUpperCase()}
        </Avatar>
        <div className="min-w-0">
          <p className="m-0 truncate text-sm font-medium text-white">{me.user.username}</p>
          <p className="m-0 truncate text-[11px] text-navy-200">{me.user.is_admin ? "System administrator" : me.user.email || "Member"}</p>
        </div>
      </div>
      <p
        onClick={() => void signOut()}
        className="m-0 mt-3 flex cursor-pointer items-center gap-3 rounded-md px-4 py-2 font-grotesk text-sm font-medium text-navy-200 transition-all duration-200 hover:bg-navy-800 hover:text-white"
      >
        <LogOut size={15} /> Sign out
      </p>
      <p className="m-0 mt-2 px-4 font-mono text-[10.5px] text-navy-500">{config.version}</p>
    </div>
  );

  return (
    <div className="flex h-dvh flex-col lg:flex-row">
      <nav className="sticky top-0 flex h-14 items-center justify-between border-0 border-b border-solid border-line bg-white px-4 lg:hidden">
        <button type="button" className="btn-sharp btn-ghost" onClick={() => setMobileOpen(true)} aria-label="Open menu">
          <MenuIcon size={20} />
        </button>
        <span className="font-grotesk text-[16px] font-bold text-ink">{title}</span>
        <span className="w-10" />
      </nav>

      <aside className="hidden h-screen flex-col border-0 border-r border-solid border-navy-700 bg-navy lg:flex" style={{ minWidth: 240, maxWidth: 240 }}>
        <Brand />
        {nav()}
        {footer()}
      </aside>

      <Drawer
        open={mobileOpen}
        onClose={() => setMobileOpen(false)}
        placement="left"
        width={280}
        closable={false}
        styles={{ body: { padding: 0, background: "#0D1245", display: "flex", flexDirection: "column" } }}
      >
        <Brand />
        {nav(() => setMobileOpen(false))}
        {footer(() => setMobileOpen(false))}
      </Drawer>

      <div className="flex min-h-0 max-w-full flex-1 flex-col overflow-hidden bg-canvas lg:max-w-screen-minus-240">
        <header
          className="hidden h-16 flex-shrink-0 items-center justify-between border-0 border-b border-solid border-line px-6 lg:flex"
          style={{ background: "rgba(247,248,252,0.85)", backdropFilter: "blur(40px)", WebkitBackdropFilter: "blur(40px)" }}
        >
          <div className="flex items-center gap-2 font-grotesk text-[13px]">
            <span className="text-muted">{config.registry_host}</span>
            <span className="text-line-soft">/</span>
            <span className="font-semibold text-ink">{title}</span>
          </div>
          <div className="flex items-center gap-2">
            <button type="button" onClick={() => setConnect(true)} className="btn-sharp btn-secondary btn-sm">
              <Terminal size={14} /> Push &amp; pull
            </button>
            <button type="button" onClick={() => navigate("/account")} className="btn-sharp btn-ghost btn-sm" aria-label="Your account">
              <UserRound size={15} />
            </button>
          </div>
        </header>
        <main className="min-h-0 flex-1 overflow-y-auto">
          <Suspense
            fallback={
              <div className="flex h-64 items-center justify-center">
                <Spin />
              </div>
            }
          >
            <Outlet />
          </Suspense>
        </main>
      </div>
      <ConnectDrawer open={connect} onClose={() => setConnect(false)} />
    </div>
  );
}
