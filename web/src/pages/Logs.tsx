import { FormEvent, useEffect, useMemo, useRef, useState } from "react";
import { useSearchParams } from "react-router-dom";
import { Copy, Download, Filter, HelpCircle, Pause, Play, Search, X } from "lucide-react";
import { api, Device, fmtDateTime, fmtNumber, isoToZonedInput, KINDS, LogEntry, SEVERITIES, zonedInputToISO } from "../api";
import { Alert, Field, Highlight, SevBadge, Spinner, useLoad, useToast } from "../components/ui";

const PERIODS = [
  { v: "15m", label: "Últimos 15 min", ms: 15 * 60e3 },
  { v: "1h", label: "Última 1 hora", ms: 3600e3 },
  { v: "6h", label: "Últimas 6 horas", ms: 6 * 3600e3 },
  { v: "24h", label: "Últimas 24 horas", ms: 24 * 3600e3 },
  { v: "7d", label: "Últimos 7 dias", ms: 7 * 86400e3 },
  { v: "30d", label: "Últimos 30 dias", ms: 30 * 86400e3 },
  { v: "custom", label: "Personalizado", ms: 0 },
];

// severity: "7" = todas, "<n" = n ou pior, "=n" = somente n
type Filters = {
  period: string;
  from: string; // datetime-local, no fuso do sistema
  to: string;
  device: string;
  kind: string;
  ip: string;
  severity: string;
  q: string;
  program: string;
  host: string;
};

const EMPTY: Filters = { period: "1h", from: "", to: "", device: "", kind: "", ip: "", severity: "7", q: "", program: "", host: "" };
const KEYS = Object.keys(EMPTY) as (keyof Filters)[];
const MAX_ROWS = 3000;
const LIVE_MS = 3000;

function fromParams(p: URLSearchParams): Filters {
  const f = { ...EMPTY };
  for (const k of KEYS) {
    const v = p.get(k);
    if (v !== null) f[k] = v;
  }
  if (!PERIODS.some((x) => x.v === f.period)) f.period = "1h";
  return f;
}

function toParams(f: Filters): URLSearchParams {
  const p = new URLSearchParams();
  for (const k of KEYS) if (f[k] && f[k] !== EMPTY[k]) p.set(k, f[k]);
  return p;
}

function buildQuery(f: Filters, extra: Record<string, string> = {}): string {
  const p = new URLSearchParams();
  if (f.period === "custom") {
    if (f.from) p.set("from", zonedInputToISO(f.from));
    if (f.to) p.set("to", zonedInputToISO(f.to));
  } else {
    const ms = PERIODS.find((x) => x.v === f.period)?.ms ?? 3600e3;
    p.set("from", new Date(Date.now() - ms).toISOString());
  }
  if (f.device) p.set("device", f.device);
  if (f.kind) p.set("kind", f.kind);
  if (f.ip.trim()) p.set("ip", f.ip.trim());
  if (f.severity.startsWith("=")) p.set("sevs", f.severity.slice(1));
  else if (f.severity.startsWith("<")) p.set("severity", f.severity.slice(1));
  if (f.q.trim()) p.set("q", f.q.trim());
  if (f.program.trim()) p.set("program", f.program.trim());
  if (f.host.trim()) p.set("host", f.host.trim());
  for (const [k, v] of Object.entries(extra)) p.set(k, v);
  return p.toString();
}

// termos positivos da pesquisa (para destacar na tela)
function highlightTerms(q: string): string[] {
  const out: string[] = [];
  const re = /(-?)"([^"]*)"?|(-?)(\S+)/g;
  let m: RegExpExecArray | null;
  while ((m = re.exec(q))) {
    if (m[2] !== undefined) {
      if (!m[1] && m[2].trim()) out.push(m[2]);
    } else if (!m[3] && m[4]) out.push(m[4]);
  }
  return out;
}

const cursorOf = (e: LogEntry) => `${BigInt(new Date(e.received_at).getTime()) * 1000000n + BigInt(subMs(e.received_at))}:${e.id}`;
// o JS só guarda milissegundos; recupera os nanos que vieram no texto ISO
function subMs(iso: string): number {
  const m = iso.match(/\.(\d+)/);
  if (!m) return 0;
  const frac = (m[1] + "000000000").slice(0, 9);
  return Number(frac.slice(3));
}

function sevLabel(v: string): string {
  if (v === "7") return "Todas";
  const s = SEVERITIES[+v.slice(1)];
  return v.startsWith("=") ? `Somente ${s?.label}` : `${s?.label} ou pior`;
}

export default function Logs() {
  const [params, setParams] = useSearchParams();
  const toast = useToast();
  const devices = useLoad(() => api.get<Device[]>("/devices"));
  const [f, setF] = useState<Filters>(() => fromParams(params));
  const [applied, setApplied] = useState<Filters>(f);
  const appliedRef = useRef(applied);
  appliedRef.current = applied;
  const [items, setItems] = useState<LogEntry[]>([]);
  const itemsRef = useRef(items);
  itemsRef.current = items;
  const [next, setNext] = useState("");
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState("");
  const [took, setTook] = useState<number | null>(null);
  const [live, setLive] = useState(false);
  const [open, setOpen] = useState<number | null>(null);
  const [help, setHelp] = useState(false);
  const reqId = useRef(0);
  const qRef = useRef<HTMLInputElement>(null);

  const set = (k: keyof Filters) => (e: React.ChangeEvent<HTMLInputElement | HTMLSelectElement>) => setF({ ...f, [k]: e.target.value });
  // selects buscam na hora; campos de texto buscam com Enter/Buscar
  const setNow = (k: keyof Filters) => (e: React.ChangeEvent<HTMLSelectElement>) => {
    const nf = { ...f, [k]: e.target.value };
    if (k === "period" && e.target.value === "custom" && !nf.from) {
      nf.from = isoToZonedInput(new Date(Date.now() - 3600e3).toISOString());
      nf.to = isoToZonedInput(new Date().toISOString());
    }
    setF(nf);
    search(nf);
  };

  const search = async (flt = f) => {
    if (flt.period === "custom" && flt.from && flt.to && flt.from >= flt.to) {
      setErr("O início do período precisa ser antes do fim.");
      return;
    }
    const id = ++reqId.current;
    setBusy(true);
    setErr("");
    setOpen(null);
    try {
      const r = await api.get<{ items: LogEntry[]; next_cursor: string; took_ms: number }>("/logs?" + buildQuery(flt));
      if (id !== reqId.current) return; // chegou uma busca mais nova
      setApplied(flt);
      setParams(toParams(flt), { replace: true });
      setItems(r.items);
      setNext(r.next_cursor);
      setTook(r.took_ms);
    } catch (e: any) {
      if (id === reqId.current) setErr(e.message);
    } finally {
      if (id === reqId.current) setBusy(false);
    }
  };

  const more = async () => {
    setBusy(true);
    try {
      const r = await api.get<{ items: LogEntry[]; next_cursor: string }>("/logs?" + buildQuery(applied, { cursor: next }));
      setItems((l) => {
        const seen = new Set(l.map((x) => x.id));
        return [...l, ...r.items.filter((x) => !seen.has(x.id))];
      });
      setNext(r.next_cursor);
    } catch (e: any) {
      toast("err", e.message);
    } finally {
      setBusy(false);
    }
  };

  useEffect(() => {
    search();
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);

  // atalho: "/" foca a pesquisa de texto
  useEffect(() => {
    const h = (e: KeyboardEvent) => {
      const tag = (e.target as HTMLElement)?.tagName;
      if (e.key === "/" && tag !== "INPUT" && tag !== "TEXTAREA" && tag !== "SELECT") {
        e.preventDefault();
        qRef.current?.focus();
      }
    };
    window.addEventListener("keydown", h);
    return () => window.removeEventListener("keydown", h);
  }, []);

  // modo ao vivo: busca só o que chegou depois do log mais novo da tela.
  // A próxima consulta só é agendada quando a anterior termina (nunca duas ao mesmo tempo).
  useEffect(() => {
    if (!live) return;
    let stop = false;
    let timer: number | undefined;
    const tick = async () => {
      if (stop) return;
      const cur = appliedRef.current;
      const newest = itemsRef.current[0];
      const extra: Record<string, string> = { limit: "500" };
      if (newest) extra.after = cursorOf(newest);
      try {
        const r = await api.get<{ items: LogEntry[] }>("/logs?" + buildQuery({ ...cur, period: cur.period === "custom" ? "1h" : cur.period }, extra));
        if (!stop && r.items.length) {
          setItems((l) => {
            const seen = new Set(l.map((x) => x.id));
            const novos = r.items.filter((x) => !seen.has(x.id)).reverse(); // vieram do mais antigo para o mais novo
            return [...novos, ...l].slice(0, MAX_ROWS);
          });
        }
      } catch {
        /* tenta de novo no próximo ciclo */
      }
      if (!stop) timer = window.setTimeout(tick, LIVE_MS);
    };
    timer = window.setTimeout(tick, LIVE_MS);
    return () => {
      stop = true;
      window.clearTimeout(timer);
    };
  }, [live]);

  const submit = (e: FormEvent) => {
    e.preventDefault();
    search();
  };
  const clear = () => {
    setF(EMPTY);
    search(EMPTY);
  };
  const quick = (patch: Partial<Filters>) => {
    const nf = { ...applied, ...patch };
    setF(nf);
    search(nf);
  };
  const exportUrl = (format: string) => `/api/v1/logs/export?${buildQuery(applied, { format })}`;

  const deviceName = (id: string) => {
    const d = devices.data?.find((x) => String(x.id) === id);
    return d ? `${d.name} (${d.ip})` : `#${id}`;
  };

  // filtros aplicados, em etiquetas removíveis
  const chips = useMemo(() => {
    const c: { k: keyof Filters; label: string }[] = [];
    if (applied.period === "custom")
      c.push({ k: "period", label: `Período: ${applied.from.replace("T", " ") || "início"} até ${applied.to.replace("T", " ") || "agora"}` });
    if (applied.device) c.push({ k: "device", label: `Equipamento: ${deviceName(applied.device)}` });
    if (applied.kind) c.push({ k: "kind", label: `Tipo: ${KINDS[applied.kind] ?? applied.kind}` });
    if (applied.severity !== "7") c.push({ k: "severity", label: `Severidade: ${sevLabel(applied.severity)}` });
    if (applied.ip) c.push({ k: "ip", label: `IP: ${applied.ip}` });
    if (applied.q) c.push({ k: "q", label: `Texto: ${applied.q}` });
    if (applied.program) c.push({ k: "program", label: `Programa: ${applied.program}` });
    if (applied.host) c.push({ k: "host", label: `Hostname: ${applied.host}` });
    return c;
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [applied, devices.data]);

  const removeChip = (k: keyof Filters) => {
    const patch: Partial<Filters> = { [k]: EMPTY[k] };
    if (k === "period") Object.assign(patch, { from: "", to: "" });
    quick(patch);
  };

  const terms = useMemo(() => highlightTerms(applied.q), [applied.q]);
  const copy = (text: string) => {
    navigator.clipboard?.writeText(text).then(
      () => toast("ok", "Copiado"),
      () => toast("err", "Não foi possível copiar"),
    );
  };

  return (
    <div className="page">
      <div className="page-head">
        <div>
          <h1>Logs</h1>
          <p>
            {fmtNumber(items.length)} registro(s) na tela{next && !live ? " (há mais antigos)" : ""}
            {took !== null && ` · consulta em ${took} ms`}
          </p>
        </div>
        <div className="btn-row">
          <button className={`btn ${live ? "primary" : ""}`} onClick={() => setLive(!live)} title="Busca o que chegar a cada 3 s, com os mesmos filtros">
            {live ? (
              <span className="live">
                <span className="pulse" /> Ao vivo <Pause size={14} />
              </span>
            ) : (
              <>
                <Play size={14} /> Ao vivo
              </>
            )}
          </button>
          <a className="btn" href={exportUrl("csv")} title="Exporta tudo o que os filtros aplicados encontram (até 2 milhões de linhas)">
            <Download size={14} /> CSV
          </a>
          <a className="btn" href={exportUrl("txt")}>
            <Download size={14} /> TXT
          </a>
        </div>
      </div>

      <form className="card" onSubmit={submit}>
        <div className="filters">
          <Field label="Período">
            <select value={f.period} onChange={setNow("period")}>
              {PERIODS.map((p) => (
                <option key={p.v} value={p.v}>
                  {p.label}
                </option>
              ))}
            </select>
          </Field>
          {f.period === "custom" && (
            <>
              <Field label="De">
                <input type="datetime-local" value={f.from} onChange={set("from")} />
              </Field>
              <Field label="Até">
                <input type="datetime-local" value={f.to} onChange={set("to")} />
              </Field>
            </>
          )}
          <Field label="Equipamento">
            <select value={f.device} onChange={setNow("device")}>
              <option value="">Todos</option>
              {devices.data
                ?.slice()
                .sort((a, b) => a.name.localeCompare(b.name, "pt-BR"))
                .map((d) => (
                  <option key={d.id} value={d.id}>
                    {d.name} ({d.ip}){d.enabled ? "" : " — desativado"}
                  </option>
                ))}
            </select>
          </Field>
          <Field label="Tipo">
            <select value={f.kind} onChange={setNow("kind")}>
              <option value="">Todos</option>
              {Object.entries(KINDS).map(([k, v]) => (
                <option key={k} value={k}>
                  {v}
                </option>
              ))}
            </select>
          </Field>
          <Field label="Severidade">
            <select value={f.severity} onChange={setNow("severity")}>
              <option value="7">Todas</option>
              <optgroup label="Esta ou mais grave">
                {SEVERITIES.slice(0, 7).map((s) => (
                  <option key={s.n} value={`<${s.n}`}>
                    {s.label} ou pior
                  </option>
                ))}
              </optgroup>
              <optgroup label="Somente esta">
                {SEVERITIES.map((s) => (
                  <option key={s.n} value={`=${s.n}`}>
                    Somente {s.label}
                  </option>
                ))}
              </optgroup>
            </select>
          </Field>
          <Field label="IP ou rede">
            <input value={f.ip} onChange={set("ip")} placeholder="10.0.0.1 ou 10.0.0.0/24" />
          </Field>
          <Field
            label={
              <span className="row" style={{ gap: 4 }}>
                Texto na mensagem
                <button type="button" className="linkbtn" onClick={() => setHelp(!help)} title="Como pesquisar">
                  <HelpCircle size={13} />
                </button>
              </span>
            }
          >
            <input ref={qRef} value={f.q} onChange={set("q")} placeholder="ex.: link down -ether1  (atalho: /)" />
          </Field>
          <Field label="Programa">
            <input value={f.program} onChange={set("program")} placeholder="ex.: pppoe" />
          </Field>
          <Field label="Hostname">
            <input value={f.host} onChange={set("host")} />
          </Field>
          <div className="btn-row" style={{ paddingBottom: 1 }}>
            <button className="btn primary" disabled={busy}>
              {busy ? <Spinner size={14} /> : <Search size={14} />} Buscar
            </button>
            <button type="button" className="btn ghost" onClick={clear}>
              <X size={14} /> Limpar
            </button>
          </div>
        </div>
        {help && (
          <div className="mt">
            <Alert kind="info">
              <b>Como pesquisar no texto:</b> palavras separadas por espaço precisam aparecer todas, em qualquer ordem (<code>link down</code>). Use aspas para
              a frase exata (<code>"link down"</code>) e um traço para excluir (<code>-ether1</code>, <code>-"keepalive"</code>). Maiúsculas não importam.
              Programa e hostname aceitam parte do nome.
            </Alert>
          </div>
        )}
        {chips.length > 0 && (
          <div className="chips">
            <Filter size={14} className="muted" />
            {chips.map((c) => (
              <span key={c.k} className="chip">
                {c.label}
                <button type="button" onClick={() => removeChip(c.k)} title="Remover este filtro">
                  <X size={12} />
                </button>
              </span>
            ))}
          </div>
        )}
      </form>

      {err && (
        <div className="mt">
          <Alert kind="bad">{err}</Alert>
        </div>
      )}

      <div className="card mt" style={{ padding: 0 }}>
        {items.length === 0 && !busy ? (
          <div className="empty">
            Nenhum log encontrado com esses filtros.{" "}
            {chips.length > 0 && (
              <button className="linkbtn" onClick={clear}>
                Limpar filtros
              </button>
            )}
          </div>
        ) : (
          <div className="loglist">
            {items.map((e) => (
              <div key={e.id} className={`logrow sev-${e.severity} ${open === e.id ? "expanded" : ""}`} onClick={() => setOpen(open === e.id ? null : e.id)}>
                <span className="ts">{fmtDateTime(e.received_at)}</span>
                <span>
                  <SevBadge n={e.severity} />
                </span>
                <span className="src" title={`${e.device_name} ${e.source_ip}`}>
                  {e.device_name || e.source_ip}
                </span>
                <span className="msg">
                  {e.program && <span className="prog">{e.program}: </span>}
                  <Highlight text={e.message} terms={terms} />
                </span>
                {open === e.id && (
                  <div className="logdetail" onClick={(ev) => ev.stopPropagation()}>
                    <span>
                      IP: <b>{e.source_ip}</b>
                    </span>
                    <span>
                      Hostname: <b>{e.hostname || "—"}</b>
                    </span>
                    <span>
                      Facility: <b>{e.facility}</b>
                    </span>
                    <span>
                      Horário no equipamento: <b>{fmtDateTime(e.reported_at)}</b>
                    </span>
                    <span>
                      Recebido: <b>{fmtDateTime(e.received_at)}</b>
                    </span>
                    <div className="acts">
                      {e.device_id ? (
                        <button className="btn" onClick={() => quick({ device: String(e.device_id), ip: "" })}>
                          <Filter size={12} /> Só este equipamento
                        </button>
                      ) : (
                        <button className="btn" onClick={() => quick({ ip: e.source_ip })}>
                          <Filter size={12} /> Só este IP
                        </button>
                      )}
                      {e.program && (
                        <button className="btn" onClick={() => quick({ program: e.program })}>
                          <Filter size={12} /> Só o programa "{e.program}"
                        </button>
                      )}
                      <button className="btn" onClick={() => quick({ severity: `=${e.severity}` })}>
                        <Filter size={12} /> Só severidade {SEVERITIES[e.severity]?.label}
                      </button>
                      <button className="btn" onClick={() => copy(e.message)}>
                        <Copy size={12} /> Copiar mensagem
                      </button>
                    </div>
                  </div>
                )}
              </div>
            ))}
          </div>
        )}
      </div>
      {next && !live && (
        <div className="row mt" style={{ justifyContent: "center" }}>
          <button className="btn" onClick={more} disabled={busy}>
            {busy && <Spinner size={14} />} Carregar mais antigos
          </button>
        </div>
      )}
    </div>
  );
}
