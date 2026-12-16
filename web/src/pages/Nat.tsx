import { FormEvent, useEffect, useState } from "react";
import { ArrowLeftRight, Download, PauseCircle, RefreshCw, Save, Search } from "lucide-react";
import { api, fmtBytes, fmtDateTime, fmtNumber, getTimezone, isoToZonedInput, NatRow, NatSettings, NatStatus, zonedInputToISO } from "../api";
import { Alert, Field, LoadBar, Loading, Spinner, useIsAdmin, useLoad, useToast } from "../components/ui";

// Consulta de NAT (CGNAT): quem usava um IP público + porta num horário (Marco Civil), ou por onde um IP privado saiu.
// Os logs de NAT por conexão chegam agrupados: uma linha por (IP privado, IP público) a cada poucos minutos,
// com a lista das portas públicas usadas. A busca é exata: a porta precisa estar na lista e o horário dentro
// do intervalo primeira–última conexão.

const MARGINS = [
  { v: 1, label: "± 1 min" },
  { v: 5, label: "± 5 min" },
  { v: 15, label: "± 15 min" },
  { v: 60, label: "± 1 hora" },
  { v: 360, label: "± 6 horas" },
];

type Form = { public_ip: string; port: string; private_ip: string; at: string; margin: number };

function query(f: Form): string {
  const p = new URLSearchParams();
  if (f.public_ip.trim()) p.set("public_ip", f.public_ip.trim());
  if (f.port.trim()) p.set("port", f.port.trim());
  if (f.private_ip.trim()) p.set("private_ip", f.private_ip.trim());
  const at = f.at ? new Date(zonedInputToISO(f.at)).getTime() : Date.now();
  const m = f.margin * 60e3;
  p.set("from", new Date(at - m).toISOString());
  p.set("to", new Date(Math.min(at + m, Date.now() + 60e3)).toISOString());
  return p.toString();
}

export default function Nat() {
  const toast = useToast();
  const isAdmin = useIsAdmin();
  const status = useLoad(() => api.get<NatStatus>("/nat/status"));
  const [f, setF] = useState<Form>({ public_ip: "", port: "", private_ip: "", at: isoToZonedInput(new Date().toISOString()), margin: 5 });
  const [items, setItems] = useState<NatRow[] | null>(null);
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState("");
  const [took, setTook] = useState<number | null>(null);
  const [asked, setAsked] = useState<Form | null>(null);

  useEffect(() => {
    const t = setInterval(status.reload, 15000);
    return () => clearInterval(t);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);

  const set = (k: keyof Form) => (e: React.ChangeEvent<HTMLInputElement | HTMLSelectElement>) =>
    setF({ ...f, [k]: k === "margin" ? Number(e.target.value) : e.target.value });

  const submit = async (e: FormEvent) => {
    e.preventDefault();
    if (!f.public_ip.trim() && !f.private_ip.trim()) {
      setErr("Informe o IP público (com a porta, se tiver) ou o IP privado.");
      return;
    }
    setBusy(true);
    setErr("");
    try {
      const r = await api.get<{ items: NatRow[]; took_ms: number }>("/nat?" + query(f));
      setItems(r.items);
      setTook(r.took_ms);
      setAsked({ ...f });
    } catch (e: any) {
      setErr(e.message);
      toast("err", e.message);
    } finally {
      setBusy(false);
    }
  };

  const port = asked?.port.trim() ? Number(asked.port) : 0;

  return (
    <div className="page">
      <div className="page-head">
        <div>
          <h1>
            <ArrowLeftRight size={20} style={{ verticalAlign: "-3px" }} /> NAT (CGNAT)
          </h1>
          <p>Quem usava um IP público e porta num horário (ofícios / Marco Civil), ou por onde um IP privado saiu.</p>
        </div>
        <button className="btn" onClick={status.reload} disabled={status.loading}>
          <RefreshCw size={15} className={status.loading ? "spin" : ""} /> Atualizar
        </button>
      </div>

      {status.data?.stats.paused && (
        <Alert kind="bad">
          <PauseCircle size={15} style={{ verticalAlign: "-3px" }} /> A gravação do NAT está <b>pausada</b>: {status.data.stats.pause_reason}
          {status.data.stats.paused_since && <> (desde {fmtDateTime(status.data.stats.paused_since)})</>}. Os outros logs continuam sendo gravados.
        </Alert>
      )}

      <form className="card" onSubmit={submit}>
        <div className="filters">
          <Field label="IP público">
            <input value={f.public_ip} onChange={set("public_ip")} placeholder="ex.: 45.235.86.140" />
          </Field>
          <Field label="Porta">
            <input value={f.port} onChange={set("port")} placeholder="ex.: 26866" inputMode="numeric" />
          </Field>
          <Field label={`Data e hora (${getTimezone()})`}>
            <input type="datetime-local" step={1} value={f.at} onChange={set("at")} />
          </Field>
          <Field label="Margem">
            <select value={f.margin} onChange={set("margin")}>
              {MARGINS.map((m) => (
                <option key={m.v} value={m.v}>
                  {m.label}
                </option>
              ))}
            </select>
          </Field>
          <Field label="IP privado (opcional)">
            <input value={f.private_ip} onChange={set("private_ip")} placeholder="ex.: 100.64.16.198" />
          </Field>
        </div>
        <div className="btn-row" style={{ marginTop: 10 }}>
          <button className="btn primary" type="submit" disabled={busy}>
            {busy ? <Spinner size={14} /> : <Search size={14} />} Buscar
          </button>
          {asked && items && items.length > 0 && (
            <a className="btn" href={"/api/v1/nat/export?" + query(asked)}>
              <Download size={14} /> CSV
            </a>
          )}
          {took !== null && items && (
            <span className="hint">
              {fmtNumber(items.length)} resultado(s) · consulta em {took} ms
            </span>
          )}
        </div>
        {err && <Alert kind="bad">{err}</Alert>}
      </form>

      {busy && !items && (
        <div className="card">
          <Loading label="Consultando o NAT…" />
        </div>
      )}
      {items && (
        <div className="card" style={{ position: "relative" }}>
          <LoadBar active={busy} />
          {items.length === 0 ? (
            <p className="hint">
              Nada encontrado nesse período. Confira o horário (o equipamento e o Quasar Logs precisam estar com o relógio certo) e tente uma margem
              maior.
            </p>
          ) : (
            <div className="table-wrap" style={{ maxHeight: 560, overflow: "auto" }}>
              <table className="tbl">
                <thead>
                  <tr>
                    <th>Primeira conexão</th>
                    <th>Última conexão</th>
                    <th>IP privado</th>
                    <th>IP público</th>
                    <th>Portas</th>
                    <th>Protocolos</th>
                    <th className="right">Eventos</th>
                    <th>Equipamento</th>
                  </tr>
                </thead>
                <tbody>
                  {items.map((r) => (
                    <tr key={r.id}>
                      <td>{fmtDateTime(r.first)}</td>
                      <td>{fmtDateTime(r.last)}</td>
                      <td>
                        <b className="mono">{r.private_ip}</b>
                      </td>
                      <td className="mono">{r.public_ip}</td>
                      <td>
                        <Ports r={r} port={port} />
                      </td>
                      <td>{r.protocols || "—"}</td>
                      <td className="right">{fmtNumber(r.hits)}</td>
                      <td>{r.device_name || r.source_ip}</td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          )}
        </div>
      )}

      {status.data ? <StatusCard s={status.data} /> : status.error ? <Alert kind="bad">{status.error}</Alert> : <Loading />}
      {isAdmin && status.data && <SettingsCard initial={status.data.settings} onSaved={status.reload} />}
    </div>
  );
}

function Ports({ r, port }: { r: NatRow; port: number }) {
  const [open, setOpen] = useState(false);
  const shown = open ? r.ports : r.ports.slice(0, 12);
  return (
    <span>
      {port > 0 && r.ports.includes(port) && <span className="badge ok">porta {port} ✓</span>}{" "}
      <span className="hint">
        {fmtNumber(r.port_count)} porta(s): <span className="mono">{shown.join(", ")}</span>
        {(r.ports.length > shown.length || r.port_count > r.ports.length) && (
          <>
            {" "}
            {r.ports.length > shown.length ? (
              <a href="#" onClick={(e) => (e.preventDefault(), setOpen(true))}>
                … ver mais
              </a>
            ) : (
              `… (+${fmtNumber(r.port_count - r.ports.length)} no CSV)`
            )}
          </>
        )}
      </span>
    </span>
  );
}

function StatusCard({ s }: { s: NatStatus }) {
  const st = s.stats;
  const g = s.storage;
  const ratio = st.rows_stored > 0 ? st.events_stored / st.rows_stored : 0;
  const pct = g.cap_bytes > 0 ? (g.bytes * 100) / g.cap_bytes : 0;
  const daysLeft = g.growth_per_day > 0 ? Math.max(0, (g.cap_bytes - g.bytes) / g.growth_per_day) : null;
  const modeLabel = st.mode === "aggregate" ? "Agrupando" : st.mode === "raw" ? "Cada linha nos logs" : "Ignorando";
  return (
    <div className="card">
      <div className="row between">
        <h2>Armazenamento do NAT</h2>
        <span className="hint">
          Modo: <b>{modeLabel}</b>
          {st.mode === "aggregate" && <> · janela de {st.window_minutes} min</>}
        </span>
      </div>
      <div className="grid kpis" style={{ marginTop: 10 }}>
        <div className="kpi">
          <span className="label">Recebidas agora</span>
          <span className="value">{fmtNumber(Math.round(st.recv_per_sec))}/s</span>
          <span className="sub">{fmtNumber(st.received)} linhas desde que o serviço subiu</span>
        </div>
        <div className="kpi">
          <span className="label">Gravadas agora</span>
          <span className="value">{fmtNumber(Math.round(st.rows_per_min))}/min</span>
          <span className="sub">
            {fmtNumber(st.rows_stored)} linhas agrupadas{ratio > 0 && <> · cada uma junta ~{fmtNumber(Math.round(ratio))} logs</>}
          </span>
        </div>
        <div className="kpi">
          <span className="label">Espaço usado</span>
          <span className="value">{fmtBytes(g.bytes)}</span>
          <span className="sub">
            de {fmtBytes(g.cap_bytes)} {g.cap_auto ? "(20% do disco)" : ""} · {pct.toFixed(0)}%
          </span>
        </div>
        <div className="kpi">
          <span className="label">Crescimento</span>
          <span className="value">{g.growth_per_day > 0 ? fmtBytes(g.growth_per_day) + "/dia" : "—"}</span>
          <span className="sub">{daysLeft !== null ? `cabem ~${fmtNumber(Math.floor(daysLeft))} dia(s) até o limite` : "medindo…"}</span>
        </div>
        <div className="kpi">
          <span className="label">Disco livre</span>
          <span className="value">{fmtBytes(s.disk.free)}</span>
          <span className="sub">{s.disk.percent >= 0 ? `${s.disk.percent.toFixed(0)}% usado` : ""}</span>
        </div>
        <div className="kpi">
          <span className="label">Em memória</span>
          <span className="value">{fmtNumber(st.open_groups)}</span>
          <span className="sub">
            grupos abertos{st.pending > 0 && <> · {fmtNumber(st.pending)} esperando o banco</>}
          </span>
        </div>
      </div>
      {(st.discarded > 0 || st.lost > 0 || st.ignored > 0) && (
        <p className="hint" style={{ marginTop: 10 }}>
          Descartadas: {st.discarded > 0 && <>{fmtNumber(st.discarded)} com a gravação pausada · </>}
          {st.lost > 0 && <>{fmtNumber(st.lost)} por acúmulo (banco fora) · </>}
          {st.ignored > 0 && <>{fmtNumber(st.ignored)} no modo «ignorar»</>}
        </p>
      )}
      {st.last_error && <Alert kind="warn">Último erro ao gravar: {st.last_error}</Alert>}
    </div>
  );
}

function SettingsCard({ initial, onSaved }: { initial: NatSettings; onSaved: () => void }) {
  const toast = useToast();
  const [f, setF] = useState<NatSettings>(initial);
  const [busy, setBusy] = useState(false);
  const save = async () => {
    setBusy(true);
    try {
      await api.put("/settings/nat", f);
      toast("ok", "Configuração salva");
      onSaved();
    } catch (e: any) {
      toast("err", e.message);
    } finally {
      setBusy(false);
    }
  };
  return (
    <div className="card">
      <h2>Configuração do NAT</h2>
      <div className="form-grid">
        <Field
          label="Logs de NAT por conexão"
          hint="«Agrupar» junta as duas linhas que o Hillstone manda por conexão (NAT444 sessionbased e Traffic NAT) e grava uma linha por cliente a cada janela. Logs de bloco de portas, Event e Threat não mudam."
        >
          <select value={f.mode} onChange={(e) => setF({ ...f, mode: e.target.value as NatSettings["mode"] })}>
            <option value="aggregate">Agrupar (recomendado)</option>
            <option value="raw">Gravar cada linha nos logs (ocupa muito espaço)</option>
            <option value="ignore">Ignorar (não guarda NAT por conexão)</option>
          </select>
        </Field>
        <Field label="Janela do agrupamento (minutos)" hint="Maior = menos linhas e menos espaço. A busca continua exata.">
          <input type="number" min={1} max={60} value={f.window_minutes} onChange={(e) => setF({ ...f, window_minutes: Number(e.target.value) })} />
        </Field>
        <Field label="Guardar NAT por (dias)" hint="0 = o mesmo prazo dos logs. O Marco Civil (art. 13) pede 1 ano dos registros de conexão.">
          <input type="number" min={0} max={3650} value={f.retention_days} onChange={(e) => setF({ ...f, retention_days: Number(e.target.value) })} />
        </Field>
        <Field
          label="Limite de espaço do NAT (MB)"
          hint="0 = 20% do disco. Passando do limite, os dias mais antigos do NAT são apagados (nunca hoje nem ontem); se só hoje e ontem já passarem, a gravação do NAT pausa até caber."
        >
          <input type="number" min={0} value={f.max_size_mb} onChange={(e) => setF({ ...f, max_size_mb: Number(e.target.value) })} />
        </Field>
      </div>
      <div className="btn-row">
        <button className="btn primary" onClick={save} disabled={busy}>
          {busy ? <Spinner size={14} /> : <Save size={14} />} Salvar
        </button>
      </div>
    </div>
  );
}
