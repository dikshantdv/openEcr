import { QueryClient, QueryClientProvider, useQuery } from "@tanstack/react-query";
import { App as AntApp, ConfigProvider, Spin } from "antd";
import { createElement } from "react";
import { BrowserRouter, Navigate, Route, Routes, useLocation } from "react-router-dom";
import Shell from "./app/Shell";
import { ROUTES } from "./app/routes";
import { EmptyState } from "./components/Bits";
import { ApiError, api, errorText, get, setCSRF, type AppConfig, type Me } from "./lib/api";
import { SessionContext } from "./lib/session";
import ChangePasswordPage from "./pages/ChangePasswordPage";
import LoginPage from "./pages/LoginPage";
import NotFoundPage from "./pages/NotFoundPage";

/** antd theme: navy primary, brick links, sharp controls. */
const theme = {
  token: {
    colorPrimary: "#0D1245",
    colorLink: "#C0443E",
    colorText: "#0D1245",
    colorTextSecondary: "#5A5F78",
    colorBorder: "#E0E2EC",
    colorBorderSecondary: "#EBECF3",
    colorError: "#C0443E",
    colorWarning: "#B7791F",
    colorSuccess: "#15795B",
    fontFamily: "Inter, system-ui, -apple-system, BlinkMacSystemFont, 'Segoe UI', sans-serif",
    fontSize: 14,
    borderRadius: 6,
  },
  components: {
    Table: { headerBg: "#F1F2F8", headerColor: "#5A5F78", headerSplitColor: "#E0E2EC", borderColor: "#EBECF3", rowHoverBg: "#F1F2F8", cellPaddingBlock: 12 },
    Button: { borderRadius: 0, controlHeight: 36, fontWeight: 600, primaryShadow: "none", defaultShadow: "none" },
    Card: { borderRadiusLG: 16 },
    Form: { labelColor: "#0D1245" },
    Input: { colorBgContainer: "#FFFFFF", colorBorder: "#D2D5E4", borderRadius: 0, controlHeight: 36, fontSize: 14 },
    InputNumber: { colorBgContainer: "#FFFFFF", colorBorder: "#D2D5E4", borderRadius: 0, controlHeight: 36, fontSize: 14 },
    Select: { colorBgContainer: "#FFFFFF", colorBorder: "#D2D5E4", borderRadius: 0, controlHeight: 36, fontSize: 14 },
    Segmented: { borderRadius: 0, borderRadiusSM: 0, itemSelectedBg: "#FFFFFF", trackBg: "#E4E6F0" },
    Drawer: { colorBgElevated: "#FFFFFF" },
    Tabs: { inkBarColor: "#C0443E", itemSelectedColor: "#0D1245", itemColor: "#5A5F78", titleFontSize: 13 },
    Switch: { colorPrimary: "#15795B", colorPrimaryHover: "#0F5E47" },
  },
};

const queryClient = new QueryClient({
  defaultOptions: {
    queries: { refetchOnWindowFocus: false, retry: (n, err) => !(err instanceof ApiError && err.status < 500) && n < 2 },
  },
});

function Splash() {
  return (
    <div className="flex h-dvh flex-col items-center justify-center gap-4 bg-canvas">
      <span className="font-grotesk text-2xl font-bold tracking-tight text-ink">openEcr</span>
      <Spin />
    </div>
  );
}

function AppRoutes() {
  const location = useLocation();
  const config = useQuery({ queryKey: ["config"], queryFn: () => get<AppConfig>("/config") });
  const me = useQuery({
    queryKey: ["me"],
    queryFn: async () => {
      try {
        const m = await get<Me>("/me");
        setCSRF(m.csrf);
        return m;
      } catch (e) {
        if (e instanceof ApiError && e.status === 401) return null;
        throw e;
      }
    },
  });

  if (config.error || me.error)
    return (
      <div className="flex h-dvh items-center justify-center bg-canvas">
        <EmptyState title="Can't reach the registry" body={errorText(config.error ?? me.error)} action={<button className="btn-sharp btn-secondary" onClick={() => window.location.reload()}>Try again</button>} />
      </div>
    );
  if (!config.data || me.data === undefined) return <Splash />;

  if (me.data === null)
    return (
      <Routes>
        <Route path="/login" element={<LoginPage config={config.data} />} />
        <Route path="*" element={<Navigate to="/login" replace state={{ from: location.pathname }} />} />
      </Routes>
    );

  const signOut = async () => {
    await api("POST", "/logout").catch(() => {});
    // A full load drops every cached query and in-memory value from the signed-in session.
    window.location.assign("/login");
  };
  if (me.data.user.must_change_password) return <ChangePasswordPage me={me.data} config={config.data} signOut={signOut} />;

  const allowed = ROUTES.filter((r) => !r.admin || me.data!.user.is_admin);
  return (
    <SessionContext.Provider value={{ me: me.data, config: config.data, signOut, refreshMe: () => void me.refetch() }}>
      <Routes>
        <Route path="/login" element={<Navigate to={(location.state as { from?: string } | null)?.from ?? "/"} replace />} />
        <Route element={<Shell />}>
          {allowed.flatMap((r) => [
            <Route key={r.path} path={r.path} element={createElement(r.element)} />,
            ...(r.children ?? []).map((c) => <Route key={`${r.path}/${c.path}`} path={`${r.path}/${c.path}`} element={createElement(c.element)} />),
          ])}
          <Route path="*" element={<NotFoundPage />} />
        </Route>
      </Routes>
    </SessionContext.Provider>
  );
}

export default function App() {
  return (
    <ConfigProvider theme={theme}>
      <AntApp>
        <QueryClientProvider client={queryClient}>
          <BrowserRouter>
            <AppRoutes />
          </BrowserRouter>
        </QueryClientProvider>
      </AntApp>
    </ConfigProvider>
  );
}
