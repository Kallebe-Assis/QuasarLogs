import { useEffect } from "react";
import { Link } from "react-router-dom";
import { Activity, AlertTriangle, Database, HardDrive, Radio, RefreshCw, ShieldAlert } from "lucide-react";
import { api, DashboardData, fmtBytes, fmtHour, fmtNumber, SEVERITIES } from "../api";
import { Alert, Loading, useLoad } from "../components/ui";

const SEV_COLORS = ["#ff7b72", "#ff7b72", "#ff7b72", "#f85149", "#d29922", "#58a6ff", "#8b949e", "#484f58"];

export default function Dashboard() {
  const { data, error, loading, reload } = useLoad(() => api.get<DashboardData>("/dashboard"));

  useEffect(() => {
    const t = setInterval(reload, 15000);
    return () => clearInterval(t);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);

  if (!data) return <div className="page">{error ? <Alert kind="bad">{error}</Alert> : <Loading />}</div>;
  const s = data.summary;
  const max = Math.max(1, ...s.hourly.map((h) => h.count));
  const sevTotal = Math.max(1, s.by_severity.reduce((a, b) => a + b, 0));
  const bad = s.by_severity.slice(0, 4).reduce((a, b) => a + b, 0);
  const diskCls = data.disk.percent >= 90 ? "bad" : data.disk.percent >= 75 ? "warn" : "";

  return (
    <div className="page">
      <div className="page-head">
        <div>
          <h1>Painel</h1>
          <p>Últimas 24 horas · atualiza a cada 15 s</p>
        </div>
        <button className="btn" onClick={reload} disabled={loading}>
          <RefreshCw size={15} className={loading ? "spin" : ""} /> Atualizar
        </button>
      </div>

      {data.ingest.last_flush_error && (
        <Alert kind="bad">
          Falha ao gravar logs no banco: {data.ingest.last_flush_error}. As mensagens ficam guardadas na fila do rsyslog até o
          banco voltar.
        </Alert>
      )}
      {s.unknown_24h > 0 && (
        <Alert kind="warn">
          {s.unknown_24h} IP(s) fora da whitelist tentaram enviar logs nas últimas 24 h (descartados).{" "}
          <Link to="/equipamentos?aba=desconhecidos">Ver e autorizar</Link>
        </Alert>
      )}

      <div className="grid kpis">
        <div className="card kpi">
          <span className="label">
            <Radio size={14} /> Enviando agora
          </span>
          <span className="value">
            {s.active_15m}
            <span className="muted" style={{ fontSize: "1rem" }}> / {s.devices_enabled}</span>
          </span>
          <span className="sub">equipamentos com log nos últimos 15 min</span>
        </div>
        <div className="card kpi">
          <span className="label">
            <AlertTriangle size={14} /> Silenciosos
          </span>
          <span className="value" style={{ color: s.silent + s.never > 0 ? "var(--warn)" : undefined }}>
            {s.silent + s.never}
          </span>
          <span className="sub">
            {s.silent} parados · {s.never} nunca enviaram
          </span>
        </div>
        <div className="card kpi">
          <span className="label">
            <Activity size={14} /> Logs em 24 h
          </span>
          <span className="value">{fmtNumber(s.logs_24h)}</span>
          <span className="sub">{data.ingest.rate_per_sec.toFixed(1)} msg/s agora</span>
        </div>
        <div className="card kpi">
          <span className="label">
            <ShieldAlert size={14} /> Erros ou pior
          </span>
          <span className="value" style={{ color: bad > 0 ? "var(--bad)" : undefined }}>
            {fmtNumber(bad)}
          </span>
          <span className="sub">severidade 0 a 3 em 24 h</span>
        </div>
        <div className="card kpi">
          <span className="label">
            <HardDrive size={14} /> Disco
          </span>
          <span className="value">{data.disk.percent >= 0 ? `${data.disk.percent.toFixed(0)}%` : "—"}</span>
          <div className={`meter ${diskCls}`}>
            <div style={{ width: `${Math.max(0, data.disk.percent)}%` }} />
          </div>
          <span className="sub">
            <Database size={11} /> banco {fmtBytes(data.db_size)} · livre {fmtBytes(data.disk.free)}
          </span>
        </div>
      </div>

      <div className="grid two mt">
        <div className="card">
          <h2>Volume por hora</h2>
          <div className="bars">
            {s.hourly.map((h) => (
              <div className="b" key={h.hour} title={`${fmtHour(h.hour)} — ${fmtNumber(h.count)} logs (${fmtNumber(h.bad)} erros)`}>
                <div className="tot" style={{ height: `${(h.count / max) * 100}%`, minHeight: h.count ? 2 : 0 }}>
                  <div className="bad" style={{ height: `${h.count ? (h.bad / h.count) * 100 : 0}%` }} />
                </div>
              </div>
            ))}
          </div>
          <div className="bars-x">
            <span>{s.hourly[0] && fmtHour(s.hourly[0].hour)}</span>
            <span>{s.hourly[12] && fmtHour(s.hourly[12].hour)}</span>
            <span>{s.hourly[23] && fmtHour(s.hourly[23].hour)}</span>
          </div>
        </div>
        <div className="card">
          <h2>Por severidade</h2>
          <div className="sevbar">
            {s.by_severity.map((n, i) =>
              n > 0 ? <div key={i} style={{ width: `${(n / sevTotal) * 100}%`, background: SEV_COLORS[i] }} /> : null,
            )}
          </div>
          <div className="legend">
            {SEVERITIES.map((sv) => (
              <div key={sv.n}>
                <span>
                  <span className="dot" style={{ background: SEV_COLORS[sv.n] }} /> {sv.label}
                </span>
                <b>{fmtNumber(s.by_severity[sv.n])}</b>
              </div>
            ))}
          </div>
        </div>
      </div>

      <div className="card mt">
        <div className="row between">
          <h2>Equipamentos que mais enviaram (24 h)</h2>
          <Link to="/equipamentos">Todos os equipamentos</Link>
        </div>
        {s.top.length === 0 ? (
          <div className="empty">
            Nenhum log recebido ainda. Aponte o syslog dos equipamentos para este servidor (porta configurada em Coleta, padrão 514) e cadastre-os em{" "}
            <Link to="/equipamentos">Equipamentos</Link>.
          </div>
        ) : (
          <div className="table-wrap">
            <table className="tbl">
              <thead>
                <tr>
                  <th>Equipamento</th>
                  <th>IP</th>
                  <th className="right">Logs</th>
                  <th className="right">Erros ou pior</th>
                  <th />
                </tr>
              </thead>
              <tbody>
                {s.top.map((t) => (
                  <tr key={t.id}>
                    <td>{t.name}</td>
                    <td className="mono">{t.ip}</td>
                    <td className="right">{fmtNumber(t.count)}</td>
                    <td className="right" style={{ color: t.bad ? "var(--bad)" : undefined }}>
                      {fmtNumber(t.bad)}
                    </td>
                    <td className="right">
                      <Link to={`/logs?device=${t.id}`}>ver logs</Link>
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        )}
      </div>
    </div>
  );
}
