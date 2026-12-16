import { ReactNode, useCallback, useEffect, useState } from "react";
import { Navigate, NavLink, Route, Routes, useLocation } from "react-router-dom";
import { FileText, KeyRound, LayoutDashboard, LogOut, Moon, Router, Settings as SettingsIcon, Sun } from "lucide-react";
import { api, Meta, setTimezone } from "./api";
import { ErrorBoundary, Loading, MetaContext, useMeta } from "./components/ui";
import { Login, Setup } from "./pages/Auth";
import Dashboard from "./pages/Dashboard";
import Logs from "./pages/Logs";
import Devices from "./pages/Devices";
import Settings from "./pages/Settings";
import ConfirmNetwork from "./pages/ConfirmNetwork";
import { ChangePassword } from "./pages/Users";

export default function App() {
  const loc = useLocation();
  const [meta, setMeta] = useState<Meta | null>(null);
  const [state, setState] = useState<"loading" | "setup" | "login" | "ready">("loading");

  const load = useCallback(async () => {
    try {
      const st = await api.get<{ needs_setup: boolean; system_name: string }>("/setup/status");
      document.title = st.system_name || "Quasar Logs";
      if (st.needs_setup) return setState("setup");
      const m = await api.get<Meta>("/meta");
      setTimezone(m.timezone);
      setMeta(m);
      setState("ready");
    } catch {
      setState("login");
    }
  }, []);

  useEffect(() => {
    load();
    const h = () => setState("login");
    window.addEventListener("ql:unauthorized", h);
    return () => window.removeEventListener("ql:unauthorized", h);
  }, [load]);

  // a confirmação de rede funciona sem login (o IP mudou e a sessão ficou no endereço antigo)
  if (loc.pathname === "/confirmar-rede") return <ConfirmNetwork />;
  if (state === "loading") return <Loading />;
  if (state === "setup") return <Setup onDone={load} />;
  if (state === "login") return <Login onDone={load} />;

  return (
    <MetaContext.Provider value={{ meta, reload: load }}>
      <Shell>
        <ErrorBoundary resetKey={loc.pathname}>
        <Routes>
          <Route path="/" element={<Dashboard />} />
          <Route path="/logs" element={<Logs />} />
          <Route path="/equipamentos" element={<Devices />} />
          <Route path="/configuracoes/*" element={<Settings />} />
          <Route path="*" element={<Navigate to="/" replace />} />
        </Routes>
        </ErrorBoundary>
      </Shell>
    </MetaContext.Provider>
  );
}

function Shell({ children }: { children: ReactNode }) {
  const { meta } = useMeta();
  const [theme, setTheme] = useState(document.documentElement.dataset.theme || "dark");
  const [pwOpen, setPwOpen] = useState(false);
  const isAdmin = meta?.user.role === "admin";

  const toggleTheme = () => {
    const t = theme === "dark" ? "light" : "dark";
    document.documentElement.dataset.theme = t;
    localStorage.setItem("ql-theme", t);
    setTheme(t);
  };
  const logout = async () => {
    await api.post("/auth/logout").catch(() => {});
    window.location.href = "/";
  };

  return (
    <div className="layout">
      <aside className="sidebar">
        <div className="brand">
          <img src="/favicon.svg" alt="" />
          <div>
            <b>{meta?.system_name || "Quasar Logs"}</b>
            <small>v{meta?.version}</small>
          </div>
        </div>
        <nav className="nav">
          <NavLink to="/" end>
            <LayoutDashboard size={17} /> Painel
          </NavLink>
          <NavLink to="/logs">
            <FileText size={17} /> Logs
          </NavLink>
          <NavLink to="/equipamentos">
            <Router size={17} /> Equipamentos
          </NavLink>
          {isAdmin && (
            <NavLink to="/configuracoes">
              <SettingsIcon size={17} /> Configurações
            </NavLink>
          )}
        </nav>
        <div className="sidebar-foot">
          <div className="who">
            <div className="avatar">{meta?.user.name.slice(0, 1).toUpperCase()}</div>
            <div>
              <b>{meta?.user.name}</b>
              <small>{isAdmin ? "Administrador" : "Operador"}</small>
            </div>
          </div>
          <div className="btn-row">
            <button className="btn ghost sm" onClick={toggleTheme} title="Alternar tema">
              {theme === "dark" ? <Sun size={15} /> : <Moon size={15} />}
            </button>
            <button className="btn ghost sm" onClick={() => setPwOpen(true)} title="Trocar minha senha">
              <KeyRound size={15} />
            </button>
            <button className="btn ghost sm" onClick={logout} title="Sair">
              <LogOut size={15} /> Sair
            </button>
          </div>
        </div>
      </aside>
      <main className="main">{children}</main>
      {pwOpen && <ChangePassword onClose={() => setPwOpen(false)} />}
    </div>
  );
}
