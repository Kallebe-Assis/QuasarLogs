import { useEffect, useState } from "react";
import { Link } from "react-router-dom";
import { Activity, AlertTriangle, Database, HardDrive, Radio, RefreshCw, ShieldAlert } from "lucide-react";
import { api, DashboardData, fmtBucket, fmtBytes, fmtNumber, SEVERITIES } from "../api";
import { Alert, Loading, useLoad, useRefresh } from "../components/ui";

type Bucket = "hour" | "day" | "month";
type VolumePoint = { hour: string; count: number; bad: number };
const BUCKETS: { v: Bucket; label: string; title: string; hint: string }[] = [
  { v: "hour", label: "Hora", title: "Volume por hora", hint: "últimas 24 horas" },
  { v: "day", label: "Dia", title: "Volume por dia", hint: "últimos 30 dias" },
  { v: "month", label: "Mês", title: "Volume por mês", hint: "últimos 12 meses (até onde a retenção guarda)" },
];

const SEV_COLORS = ["#ff7b72", "#ff7b72", "#ff7b72", "#f85149", "#d29922", "#58a6ff", "#8b949e", "#484f58"];

export default function Dashboard() {
  const { data, error, reload, refresh } = useLoad(() => api.get<DashboardData>("/dashboard"));
  const [by, setBy] = useState<Bucket>(() => (localStorage.getItem("ql_volume_by") as Bucket) || "hour");
  const vol = useLoad(() => api.get<{ by: Bucket; points: VolumePoint[] }>(`/dashboard/volume?by=${by}`), [by]);
  const runRefresh = useRefresh();

  useEffect(() => {
    const t = setInterval(() => (reload(), vol.reload()), 15000);
    return () => clearInterval(t);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [by]);
  const pick = (b: Bucket) => {
    setBy(b);
    localStorage.setItem("ql_volume_by", b);
  };

  if (!data) return <div className="page">{error ? <Alert kind="bad">{error}</Alert> : <Loading />}</div>;
  const s = data.summary;
  const bk = BUCKETS.find((x) => x.v === by)!;
  const pts = vol.data?.by === by ? vol.data.points : [];
  const max = Math.max(1, ...pts.map((h) => h.count));
  const mid = Math.floor(pts.length / 2);
  const sevTotal = Math.max(1, s.by_severity.reduce((a, b) => a + b, 0));
  const bad = s.by_severity.slice(0, 4).reduce((a, b) => a + b, 0);
  const diskCls = data.disk.percent >= 90 ? "bad" : data.disk.percent >= 75 ? "warn" : "";

  return (
    <div className="page">
      <div className="page-head">
        <div>
          <h1>Dashboard</h1>
          <p>Últimas 24 horas · atualiza a cada 15 s</p>
        </div>
        <button className="btn" onClick={() => runRefresh(() => Promise.all([refresh(), vol.refresh()]), "Dashboard atualizado")}>
          <RefreshCw size={15} /> Atualizar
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
          <div className="row between">
            <h2>
              {bk.title} <span className="hint">· {bk.hint}</span>
            </h2>
            <div className="seg" role="group" aria-label="Agrupar o volume por">
              {BUCKETS.map((b) => (
                <button key={b.v} type="button" className={by === b.v ? "on" : ""} onClick={() => pick(b.v)}>
                  {b.label}
                </button>
              ))}
            </div>
          </div>
          {!vol.data && !vol.error && <Loading />}
          {vol.error && <Alert kind="bad">{vol.error}</Alert>}
          <div className={`bars ${by !== "hour" ? "wide" : ""}`}>
            {pts.map((h) => (
              <div className="b" key={h.hour} title={`${fmtBucket(h.hour, by)} — ${fmtNumber(h.count)} logs (${fmtNumber(h.bad)} erros)`}>
                <div className="tot" style={{ height: `${(h.count / max) * 100}%`, minHeight: h.count ? 2 : 0 }}>
                  <div className="bad" style={{ height: `${h.count ? (h.bad / h.count) * 100 : 0}%` }} />
                </div>
              </div>
            ))}
          </div>
          <div className="bars-x">
            <span>{pts[0] && fmtBucket(pts[0].hour, by)}</span>
            <span>{pts[mid] && fmtBucket(pts[mid].hour, by)}</span>
            <span>{pts.length > 0 && fmtBucket(pts[pts.length - 1].hour, by)}</span>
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
