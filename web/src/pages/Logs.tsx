import { FormEvent, useEffect, useMemo, useRef, useState } from "react";
import { useSearchParams } from "react-router-dom";
import { ChevronLeft, ChevronRight, ChevronsLeft, ChevronsRight, Copy, Download, Filter, HelpCircle, Pause, Play, RefreshCw, Search, SlidersHorizontal, X } from "lucide-react";
import { api, Device, fmtDateTime, fmtNumber, isoToZonedInput, KINDS, copyText, LogEntry, matchText, SEVERITIES, zonedInputToISO } from "../api";
import { Alert, DateTime24, Field, Highlight, LoadBar, Loading, Modal, MultiSelect, SevBadge, Spinner, useLoad, useRefresh, useToast } from "../components/ui";

const PERIODS = [
  { v: "15m", label: "Últimos 15 min", ms: 15 * 60e3 },
  { v: "1h", label: "Última 1 hora", ms: 3600e3 },
  { v: "6h", label: "Últimas 6 horas", ms: 6 * 3600e3 },
  { v: "24h", label: "Últimas 24 horas", ms: 24 * 3600e3 },
  { v: "7d", label: "Últimos 7 dias", ms: 7 * 86400e3 },
  { v: "30d", label: "Últimos 30 dias", ms: 30 * 86400e3 },
  { v: "custom", label: "Personalizado", ms: 0 },
];

// severity: "7" = todas, "<n" = n ou pior, "=a,b" = somente essas. device/kind/facility: listas separadas por vírgula.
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
  not_device: string; // esconde estes equipamentos
  facility: string;
  any: string; // pelo menos um destes termos
  not: string; // nenhum destes termos
  not_program: string;
  not_host: string;
};

const EMPTY: Filters = { period: "1h", from: "", to: "", device: "", kind: "", ip: "", severity: "7", q: "", program: "", host: "", not_device: "", facility: "", any: "", not: "", not_program: "", not_host: "" };
const KEYS = Object.keys(EMPTY) as (keyof Filters)[];
const PAGE_SIZES = [50, 100, 200, 500];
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
    // com o fim fixado (paginação), o início anda junto: a janela fica a mesma entre as páginas
    const end = extra.to ? Date.parse(extra.to) : Date.now();
    p.set("from", new Date(end - ms).toISOString());
  }
  if (f.device) p.set("device", f.device);
  if (f.kind) p.set("kind", f.kind);
  if (f.ip.trim()) p.set("ip", f.ip.trim());
  if (f.severity.startsWith("=")) p.set("sevs", f.severity.slice(1));
  else if (f.severity.startsWith("<")) p.set("severity", f.severity.slice(1));
  if (f.q.trim()) p.set("q", f.q.trim());
  if (f.program.trim()) p.set("program", f.program.trim());
  if (f.host.trim()) p.set("host", f.host.trim());
  for (const k of ["not_device", "facility", "any", "not", "not_program", "not_host"] as const) if (f[k].trim()) p.set(k, f[k].trim());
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

// posição na lista: página idx contada do início (mais novos) ou do fim (mais antigos)
type Pos = { fromEnd: boolean; idx: number };
const MAX_OFFSET = 200_000; // mesmo teto do servidor (store.MaxOffset)

// quantas páginas existem (null = total desconhecido ou acima do teto)
function pageCount(total: number | null, capped: boolean, size: number): number | null {
  if (total === null || capped) return null;
  return Math.max(1, Math.ceil(total / size));
}

// pageRequest traduz a posição em limit/offset. Com o total exato, a posição fica sempre "do início"
// e páginas da segunda metade são buscadas a partir do fim (rápido mesmo na última página).
function pageRequest(p: Pos, size: number, total: number | null, capped: boolean): { pos: Pos; params: Record<string, string> } {
  const pages = pageCount(total, capped, size);
  if (pages !== null && total !== null) {
    let idx = p.fromEnd ? pages - 1 - p.idx : p.idx;
    idx = Math.min(Math.max(0, idx), pages - 1);
    const start = idx * size;
    if (start > total / 2) {
      const endOff = Math.max(0, total - (idx + 1) * size);
      const lim = Math.max(1, total - start - endOff);
      return { pos: { fromEnd: false, idx }, params: { limit: String(lim), offset: String(endOff), from_end: "1" } };
    }
    return { pos: { fromEnd: false, idx }, params: { limit: String(size), offset: String(start) } };
  }
  const idx = Math.min(Math.max(0, p.idx), Math.floor(MAX_OFFSET / size));
  const params: Record<string, string> = { limit: String(size), offset: String(idx * size) };
  if (p.fromEnd) params.from_end = "1";
  return { pos: { fromEnd: p.fromEnd, idx }, params };
}

// severity: "7" = todas, "<n" = n ou pior, "=a,b,c" = somente essas
function sevSet(v: string): Set<number> {
  if (v.startsWith("<")) return new Set(Array.from({ length: +v.slice(1) + 1 }, (_, i) => i));
  if (v.startsWith("=")) return new Set(v.slice(1).split(",").map(Number).filter((n) => n >= 0 && n <= 7));
  return new Set();
}
function sevFromSet(s: Set<number>): string {
  if (s.size === 0 || s.size === 8) return "7";
  const l = [...s].sort((a, b) => a - b);
  if (l[0] === 0 && l[l.length - 1] === l.length - 1 && l.length < 8) return `<${l.length - 1}`;
  return "=" + l.join(",");
}

function sevLabel(v: string): string {
  if (v === "7") return "Todas";
  if (v.startsWith("<")) return `${SEVERITIES[+v.slice(1)]?.label} ou pior`;
  const l = [...sevSet(v)].sort((a, b) => a - b).map((n) => SEVERITIES[n]?.label);
  return l.length === 1 ? `Somente ${l[0]}` : l.join(", ");
}

const FACILITIES = [
  "kern", "user", "mail", "daemon", "auth", "syslog", "lpr", "news", "uucp", "cron", "authpriv", "ftp",
  "ntp", "security", "console", "solaris-cron", "local0", "local1", "local2", "local3", "local4", "local5", "local6", "local7",
];

const list = (s: string) => s.split(",").map((x) => x.trim()).filter(Boolean);

// pesquisa e filtros avançados: quantos filtros (fora a pesquisa e o período) estão preenchidos
const ADV_KEYS: (keyof Filters)[] = ["device", "not_device", "kind", "ip", "program", "not_program", "host", "not_host", "facility", "any", "not"];
function advancedCount(f: Filters): number {
  return ADV_KEYS.filter((k) => f[k].trim() !== "").length + (f.severity !== "7" ? 1 : 0);
}

function splitTs(iso: string): [string, string] {
  const s = fmtDateTime(iso); // "16/12/26, 17:32:28"
  const i = s.indexOf(",");
  return i > 0 ? [s.slice(0, i), s.slice(i + 1).trim()] : ["", s];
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
  const [pageSize, setPageSize] = useState<number>(() => {
    const v = Number(localStorage.getItem("ql-logs-page-size"));
    return PAGE_SIZES.includes(v) ? v : 50;
  });
  const pageSizeRef = useRef(pageSize);
  pageSizeRef.current = pageSize;
  // posição: página idx contada do início (mais novos) ou, com fromEnd, do fim (mais antigos; usado quando o total passa do teto)
  const [pos, setPos] = useState<Pos>({ fromEnd: false, idx: 0 });
  const [total, setTotal] = useState<number | null>(null);
  const [capped, setCapped] = useState(false);
  const totalRef = useRef<{ total: number | null; capped: boolean }>({ total: null, capped: false });
  totalRef.current = { total, capped };
  // fim do período fixado na busca: trocar de página não "anda" a janela de tempo
  const snapTo = useRef("");
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState("");
  const [took, setTook] = useState<number | null>(null);
  const [live, setLive] = useState(false);
  const [open, setOpen] = useState<number | null>(null);
  const [help, setHelp] = useState(false);
  const [showFilters, setShowFilters] = useState(false);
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
    if (k === "period" && e.target.value === "custom") return; // espera escolher as datas
    search(nf);
  };

  // load busca uma página. recount = conta o total de novo (nova busca ou atualizar).
  const load = async (flt: Filters, p: Pos, recount: boolean, size = pageSizeRef.current) => {
    if (flt.period === "custom" && flt.from && flt.to && flt.from >= flt.to) {
      setErr("O início do período precisa ser antes do fim.");
      return;
    }
    const id = ++reqId.current;
    setBusy(true);
    setErr("");
    setOpen(null);
    try {
      if (recount && flt.period !== "custom") snapTo.current = new Date().toISOString();
      const extra: Record<string, string> = {};
      if (flt.period !== "custom" && snapTo.current) extra.to = snapTo.current;
      let t = totalRef.current;
      const firstPage = !p.fromEnd && p.idx === 0;
      if (recount && !firstPage) {
        // para outra página, conta antes para saber de que ponta buscar
        const c = await api.get<{ total?: number; total_capped?: boolean }>("/logs?" + buildQuery(flt, { ...extra, limit: "1", count: "1" }));
        if (id !== reqId.current) return;
        t = { total: c.total ?? null, capped: !!c.total_capped };
      }
      const req = pageRequest(p, size, t.total, t.capped);
      if (recount && firstPage) req.params.count = "1"; // 1ª página: a contagem vem junto
      const r = await api.get<{ items: LogEntry[]; took_ms: number; total?: number; total_capped?: boolean }>(
        "/logs?" + buildQuery(flt, { ...extra, ...req.params }),
      );
      if (id !== reqId.current) return; // chegou uma busca mais nova
      if (recount && firstPage) t = { total: r.total ?? null, capped: !!r.total_capped };
      setApplied(flt);
      setParams(toParams(flt), { replace: true });
      setItems(r.items);
      setTook(r.took_ms);
      setPos(req.pos);
      setTotal(t.total);
      setCapped(t.capped);
    } catch (e: any) {
      if (id === reqId.current) setErr(e.message);
      return e.message as string; // o «Atualizar» mostra o erro no aviso
    } finally {
      if (id === reqId.current) setBusy(false);
    }
    return "";
  };

  const search = (flt = f) => load(flt, { fromEnd: false, idx: 0 }, true);
  const goTo = (p: Pos) => load(applied, p, false);
  const runRefresh = useRefresh();
  const refresh = () =>
    runRefresh(async () => {
      const e = await load(applied, pos, true);
      if (e) throw new Error(e);
    }, "Logs atualizados");
  const changeSize = (n: number) => {
    localStorage.setItem("ql-logs-page-size", String(n));
    setPageSize(n);
    load(applied, { fromEnd: false, idx: 0 }, false, n);
  };

  useEffect(() => {
    search();
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);

  // atalho: "/" foca a pesquisa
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

  // modo ao vivo: fica na 1ª página e busca só o que chegou depois do log mais novo da tela.
  // A próxima consulta só é agendada quando a anterior termina (nunca duas ao mesmo tempo).
  useEffect(() => {
    if (!live) return;
    load(appliedRef.current, { fromEnd: false, idx: 0 }, true);
    let stop = false;
    let timer: number | undefined;
    const tick = async () => {
      if (stop) return;
      const cur = appliedRef.current;
      const newest = itemsRef.current[0];
      const extra: Record<string, string> = { limit: "500" };
      if (newest) extra.after = cursorOf(newest);
      const id = reqId.current; // se uma busca nova começar no meio, esta resposta (filtro antigo) é descartada
      try {
        const r = await api.get<{ items: LogEntry[] }>("/logs?" + buildQuery(cur, extra));
        if (!stop && id === reqId.current && r.items.length) {
          setItems((l) => {
            const seen = new Set(l.map((x) => x.id));
            const novos = r.items.filter((x) => !seen.has(x.id)); // o servidor já devolve do mais novo para o mais antigo
            if (novos.length) setTotal((t) => (t === null ? t : t + novos.length));
            return [...novos, ...l].slice(0, pageSizeRef.current);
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
    // eslint-disable-next-line react-hooks/exhaustive-deps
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
  // exporta a mesma janela da tela (período relativo fica preso ao fim da última busca)
  const exportUrl = (format: string) =>
    `/api/v1/logs/export?${buildQuery(applied, applied.period !== "custom" && snapTo.current ? { format, to: snapTo.current } : { format })}`;

  const deviceName = (id: string) => {
    const d = devices.data?.find((x) => String(x.id) === id);
    return d ? d.name : `#${id}`;
  };
  const names = (v: string) => list(v).map(deviceName).join(", ");

  // filtros aplicados, em etiquetas removíveis
  const chips = useMemo(() => {
    const c: { k: keyof Filters; label: string }[] = [];
    if (applied.period === "custom")
      c.push({ k: "period", label: `Período: ${applied.from.replace("T", " ") || "início"} até ${applied.to.replace("T", " ") || "agora"}` });
    if (applied.device) c.push({ k: "device", label: `Equipamento: ${names(applied.device)}` });
    if (applied.not_device) c.push({ k: "not_device", label: `Sem: ${names(applied.not_device)}` });
    if (applied.kind) c.push({ k: "kind", label: `Tipo: ${list(applied.kind).map((k) => KINDS[k] ?? k).join(", ")}` });
    if (applied.facility) c.push({ k: "facility", label: `Facility: ${list(applied.facility).map((n) => FACILITIES[+n] ?? n).join(", ")}` });
    if (applied.severity !== "7") c.push({ k: "severity", label: `Severidade: ${sevLabel(applied.severity)}` });
    if (applied.ip) c.push({ k: "ip", label: `IP: ${applied.ip}` });
    if (applied.q) c.push({ k: "q", label: `Pesquisa: ${applied.q}` });
    if (applied.any) c.push({ k: "any", label: `Qualquer um: ${applied.any}` });
    if (applied.not) c.push({ k: "not", label: `Não contém: ${applied.not}` });
    if (applied.program) c.push({ k: "program", label: `Programa: ${applied.program}` });
    if (applied.not_program) c.push({ k: "not_program", label: `Programa não: ${applied.not_program}` });
    if (applied.host) c.push({ k: "host", label: `Hostname: ${applied.host}` });
    if (applied.not_host) c.push({ k: "not_host", label: `Hostname não: ${applied.not_host}` });
    return c;
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [applied, devices.data]);

  const removeChip = (k: keyof Filters) => {
    const patch: Partial<Filters> = { [k]: EMPTY[k] };
    if (k === "period") Object.assign(patch, { from: "", to: "" });
    quick(patch);
  };

  const terms = useMemo(() => [...highlightTerms(applied.q), ...highlightTerms(applied.any)], [applied.q, applied.any]);
  const copy = (text: string) => {
    copyText(text).then((ok) => (ok ? toast("ok", "Copiado") : toast("err", "Não foi possível copiar")));
  };

  const adv = advancedCount(f);
  // navegação: "anterior" = mais novos, "próxima" = mais antigos
  const pages = pageCount(total, capped, pageSize);
  let atStart: boolean, atEnd: boolean, prevPos: Pos, nextPos: Pos, pageLabel: string;
  if (pages !== null) {
    atStart = pos.idx <= 0;
    atEnd = pos.idx >= pages - 1;
    prevPos = { fromEnd: false, idx: pos.idx - 1 };
    nextPos = { fromEnd: false, idx: pos.idx + 1 };
    pageLabel = `Página ${fmtNumber(pos.idx + 1)} de ${fmtNumber(pages)}`;
  } else if (!pos.fromEnd) {
    atStart = pos.idx <= 0;
    atEnd = items.length < pageSize || (pos.idx + 1) * pageSize >= MAX_OFFSET;
    prevPos = { fromEnd: false, idx: pos.idx - 1 };
    nextPos = { fromEnd: false, idx: pos.idx + 1 };
    pageLabel = `Página ${fmtNumber(pos.idx + 1)}`;
  } else {
    atStart = false;
    atEnd = pos.idx <= 0;
    prevPos = { fromEnd: true, idx: pos.idx + 1 };
    nextPos = { fromEnd: true, idx: pos.idx - 1 };
    pageLabel = pos.idx === 0 ? "Última página" : `${fmtNumber(pos.idx)} antes da última`;
  }
  const lock = busy || live;
  const totalLabel = total === null ? "?" : fmtNumber(total) + (capped ? "+" : "");
  const pager = (
    <div className="pager">
      <span className="hint">
        <b className="pager-count" title="Logs nesta página / total encontrado com os filtros">
          {fmtNumber(items.length)} / {totalLabel}
        </b>
        {capped && " · mais de 200 mil: refine a busca para ver o total exato"}
        {took !== null && ` · ${took} ms`}
      </span>
      <div className="pager-ctrl">
        <label className="hint">
          Por página{" "}
          <select value={pageSize} onChange={(e) => changeSize(Number(e.target.value))} disabled={busy}>
            {PAGE_SIZES.map((n) => (
              <option key={n} value={n}>
                {n}
              </option>
            ))}
          </select>
        </label>
        <span className="pager-page">{pageLabel}</span>
        <div className="pager-nav">
          <button className="icon-btn" onClick={() => goTo({ fromEnd: false, idx: 0 })} disabled={lock || atStart} title="Início (mais novos)">
            <ChevronsLeft size={16} />
          </button>
          <button className="icon-btn" onClick={() => goTo(prevPos)} disabled={lock || atStart} title="Página anterior (mais novos)">
            <ChevronLeft size={16} />
          </button>
          <button className="icon-btn subtle" onClick={refresh} disabled={lock} title="Atualizar (busca de novo e recalcula o total)">
            <RefreshCw size={13} />
          </button>
          <button className="icon-btn" onClick={() => goTo(nextPos)} disabled={lock || atEnd} title="Próxima página (mais antigos)">
            <ChevronRight size={16} />
          </button>
          <button className="icon-btn" onClick={() => goTo({ fromEnd: true, idx: 0 })} disabled={lock || atEnd} title="Final (mais antigos)">
            <ChevronsRight size={16} />
          </button>
        </div>
      </div>
    </div>
  );

  return (
    <div className="page">
      <div className="page-head">
        <div>
          <h1>Logs</h1>
          <p>Tudo o que os equipamentos autorizados enviaram, do mais novo para o mais antigo.</p>
        </div>
        <div className="btn-row">
          <button
            className={`btn ${live ? "primary" : ""}`}
            onClick={() => setLive(!live)}
            disabled={!live && applied.period === "custom"}
            title={applied.period === "custom" ? "O ao vivo só funciona com período relativo (ex.: Última 1 hora)" : "Busca o que chegar a cada 3 s, com os mesmos filtros"}
          >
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

      <form className="card searchcard" onSubmit={submit}>
        <div className="searchbar big">
          <div className="bigsearch">
            {busy ? <Spinner size={18} /> : <Search size={18} />}
            <input ref={qRef} value={f.q} onChange={set("q")} placeholder='Pesquisar nos logs…  ex.: link down -ether1   "frase exata"   (atalho: /)' />
            {f.q && (
              <button type="button" className="clearq" onClick={() => quick({ q: "" })} title="Limpar pesquisa">
                <X size={15} />
              </button>
            )}
            <button type="button" className="clearq" onClick={() => setHelp(!help)} title="Como pesquisar">
              <HelpCircle size={15} />
            </button>
          </div>
          <select className="period" value={f.period} onChange={setNow("period")} title="Período">
            {PERIODS.map((p) => (
              <option key={p.v} value={p.v}>
                {p.label}
              </option>
            ))}
          </select>
          <button
            type="button"
            className={`btn iconbtn ${showFilters ? "active" : ""}`}
            onClick={() => setShowFilters(true)}
            title="Filtros detalhados"
          >
            <SlidersHorizontal size={16} /> <span className="hide-sm">Filtros</span>
            {adv > 0 && <span className="countdot">{adv}</span>}
          </button>
          <button className="btn primary" disabled={busy}>
            {busy ? <Spinner size={14} /> : <Search size={14} />} Buscar
          </button>
        </div>

        {f.period === "custom" && (
          <div className="filters mt">
            <Field label="De" plain>
              <DateTime24 value={f.from} onChange={(v) => setF({ ...f, from: v })} />
            </Field>
            <Field label="Até" plain>
              <DateTime24 value={f.to} onChange={(v) => setF({ ...f, to: v })} />
            </Field>
          </div>
        )}

        {help && (
          <div className="mt">
            <Alert kind="info">
              <b>Como pesquisar:</b> palavras separadas por espaço precisam aparecer todas, em qualquer ordem (<code>link down</code>). Use aspas para a frase
              exata (<code>"link down"</code>) e um traço para excluir (<code>-ether1</code>, <code>-"keepalive"</code>). Maiúsculas não importam. Programa e
              hostname (nos filtros) aceitam parte do nome.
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

      {showFilters && (
        <FilterModal
          initial={f}
          devices={devices.data ?? []}
          onClose={() => setShowFilters(false)}
          onApply={(nf) => {
            setShowFilters(false);
            setF(nf);
            search(nf);
          }}
        />
      )}

      {err && (
        <div className="mt">
          <Alert kind="bad">{err}</Alert>
        </div>
      )}

      <div className="card mt logcard">
        <LoadBar active={busy} />
        {pager}
        {items.length === 0 && busy ? (
          <Loading label="Buscando logs…" />
        ) : items.length === 0 ? (
          <div className="empty">
            Nenhum log encontrado com esses filtros.{" "}
            {chips.length > 0 && (
              <button className="linkbtn" onClick={clear}>
                Limpar filtros
              </button>
            )}
          </div>
        ) : (
          <div className={`loglist ${busy ? "dim" : ""}`}>
            {items.map((e) => {
              const [d, t] = splitTs(e.received_at);
              return (
                <div key={e.id} className={`logrow sev-${e.severity} ${open === e.id ? "expanded" : ""}`} onClick={() => setOpen(open === e.id ? null : e.id)}>
                  <span className="ts" title={fmtDateTime(e.received_at)}>
                    <b>{t}</b>
                    <small>{d}</small>
                  </span>
                  <span className="sev">
                    <SevBadge n={e.severity} />
                  </span>
                  <span className="src" title={`${e.device_name} ${e.source_ip}`}>
                    {e.device_name || e.source_ip}
                    {e.device_name && <small>{e.source_ip}</small>}
                  </span>
                  <span className="msg">
                    {e.program && <span className="prog">{e.program}</span>}
                    <Highlight text={e.message} terms={terms} />
                  </span>
                  {open === e.id && (
                    <div className="logdetail" onClick={(ev) => ev.stopPropagation()}>
                      <dl>
                        <div>
                          <dt>IP de origem</dt>
                          <dd>{e.source_ip}</dd>
                        </div>
                        <div>
                          <dt>Hostname</dt>
                          <dd>{e.hostname || "—"}</dd>
                        </div>
                        <div>
                          <dt>Facility</dt>
                          <dd>{e.facility}</dd>
                        </div>
                        <div>
                          <dt>Programa</dt>
                          <dd>{e.program || "—"}</dd>
                        </div>
                        <div>
                          <dt>Horário no equipamento</dt>
                          <dd>{fmtDateTime(e.reported_at)}</dd>
                        </div>
                        <div>
                          <dt>Recebido</dt>
                          <dd>{fmtDateTime(e.received_at)}</dd>
                        </div>
                      </dl>
                      <div className="acts">
                        {e.device_id ? (
                          <button className="btn sm" onClick={() => quick({ device: String(e.device_id), ip: "" })}>
                            <Filter size={12} /> Só este equipamento
                          </button>
                        ) : (
                          <button className="btn sm" onClick={() => quick({ ip: e.source_ip })}>
                            <Filter size={12} /> Só este IP
                          </button>
                        )}
                        {e.program && (
                          <button className="btn sm" onClick={() => quick({ program: e.program })} title={e.program}>
                            <Filter size={12} /> Só este programa
                          </button>
                        )}
                        <button className="btn sm" onClick={() => quick({ severity: `=${e.severity}` })}>
                          <Filter size={12} /> Só severidade {SEVERITIES[e.severity]?.label}
                        </button>
                        <button className="btn sm" onClick={() => copy(e.message)}>
                          <Copy size={12} /> Copiar mensagem
                        </button>
                      </div>
                    </div>
                  )}
                </div>
              );
            })}
          </div>
        )}
        {items.length > 0 && pager}
      </div>
    </div>
  );
}

// ---------------- modal de filtros detalhados ----------------

function FilterModal(props: { initial: Filters; devices: Device[]; onClose: () => void; onApply: (f: Filters) => void }) {
  const [d, setD] = useState<Filters>(props.initial);
  const [devQ, setDevQ] = useState("");
  // equipamentos: "só estes" (device) ou "menos estes" (not_device)
  const [devMode, setDevMode] = useState<"in" | "out">(props.initial.not_device && !props.initial.device ? "out" : "in");
  const devKey = devMode === "in" ? "device" : "not_device";
  const selDev = new Set(list(d[devKey]));
  const sev = sevSet(d.severity);
  const kinds = new Set(list(d.kind));
  const facs = new Set(list(d.facility));

  const upd = (patch: Partial<Filters>) => setD((x) => ({ ...x, ...patch }));
  const txt = (k: keyof Filters) => (e: React.ChangeEvent<HTMLInputElement>) => upd({ [k]: e.target.value });
  const toggle = (set: Set<string>, v: string) => {
    const n = new Set(set);
    n.has(v) ? n.delete(v) : n.add(v);
    return [...n].join(",");
  };
  const switchMode = (m: "in" | "out") => {
    if (m === devMode) return;
    // leva a seleção para o outro modo
    upd(m === "in" ? { device: d.not_device, not_device: "" } : { not_device: d.device, device: "" });
    setDevMode(m);
  };
  const setSev = (s: Set<number>) => upd({ severity: sevFromSet(s) });
  const toggleSev = (n: number) => {
    const s = new Set(sev);
    s.has(n) ? s.delete(n) : s.add(n);
    setSev(s);
  };
  const range = (max: number) => new Set(Array.from({ length: max + 1 }, (_, i) => i));

  const devs = props.devices
    .slice()
    .sort((a, b) => a.name.localeCompare(b.name, "pt-BR"))
    .filter((x) => matchText(devQ, x.name, x.ip, KINDS[x.kind] ?? x.kind));
  const usedFacs = FACILITIES.map((name, n) => ({ name, n }));
  const count = advancedCount(d) + (d.q.trim() ? 1 : 0) + (d.period !== EMPTY.period ? 1 : 0);
  const submit = (e?: FormEvent) => {
    e?.preventDefault();
    props.onApply(d);
  };

  return (
    <Modal
      title="Filtros dos logs"
      width={1248}
      onClose={props.onClose}
      footer={
        <>
          <span className="hint grow">{count > 0 ? `${count} filtro(s) preenchido(s)` : "Nenhum filtro: mostra tudo do período"}</span>
          <button type="button" className="btn ghost" onClick={() => setD({ ...EMPTY })}>
            <X size={14} /> Limpar tudo
          </button>
          <button type="button" className="btn" onClick={props.onClose}>
            Cancelar
          </button>
          <button type="button" className="btn primary" onClick={() => submit()}>
            <Filter size={14} /> Aplicar filtros
          </button>
        </>
      }
    >
      <form className="fmodal" onSubmit={submit}>
        <button type="submit" hidden />
        {/* Período */}
        <section className="fsec">
          <h4>Período</h4>
          <div className="pills">
            {PERIODS.map((p) => (
              <button
                type="button"
                key={p.v}
                className={`pill ${d.period === p.v ? "on" : ""}`}
                onClick={() => {
                  const patch: Partial<Filters> = { period: p.v };
                  if (p.v === "custom" && !d.from) {
                    patch.from = isoToZonedInput(new Date(Date.now() - 3600e3).toISOString());
                    patch.to = isoToZonedInput(new Date().toISOString());
                  }
                  upd(patch);
                }}
              >
                {p.label}
              </button>
            ))}
          </div>
          {d.period === "custom" && (
            <div className="frow mt">
              <Field label="De" plain>
                <DateTime24 value={d.from} onChange={(v) => upd({ from: v })} />
              </Field>
              <Field label="Até" plain>
                <DateTime24 value={d.to} onChange={(v) => upd({ to: v })} />
              </Field>
            </div>
          )}
        </section>

        <div className="fgrid">
          {/* Equipamentos */}
          <section className="fsec">
            <div className="fsec-head">
              <h4>Equipamentos</h4>
              <div className="seg">
                <button type="button" className={devMode === "in" ? "on" : ""} onClick={() => switchMode("in")}>
                  Só os marcados
                </button>
                <button type="button" className={devMode === "out" ? "on" : ""} onClick={() => switchMode("out")}>
                  Esconder os marcados
                </button>
              </div>
            </div>
            <input className="fsearch" value={devQ} onChange={(e) => setDevQ(e.target.value)} placeholder="Procurar equipamento por nome, IP ou tipo…" />
            <div className="checklist">
              {devs.length === 0 && <span className="hint">Nenhum equipamento.</span>}
              {devs.map((x) => (
                <label key={x.id} className={`checkitem ${selDev.has(String(x.id)) ? "on" : ""}`}>
                  <input type="checkbox" checked={selDev.has(String(x.id))} onChange={() => upd({ [devKey]: toggle(selDev, String(x.id)) })} />
                  <span className="grow">
                    {x.name} <span className="hint mono">{x.ip}</span>
                  </span>
                  <span className="hint">{KINDS[x.kind] ?? x.kind}</span>
                  {!x.enabled && <span className="badge muted">desativado</span>}
                </label>
              ))}
            </div>
            <div className="hint">
              {selDev.size > 0 ? `${selDev.size} marcado(s) · ` : ""}
              {selDev.size > 0 && (
                <button type="button" className="linkbtn" onClick={() => upd({ [devKey]: "" })}>
                  desmarcar todos
                </button>
              )}
            </div>
            <h5>Tipo de equipamento</h5>
            <MultiSelect
              options={Object.entries(KINDS).map(([value, label]) => ({ value, label }))}
              selected={kinds}
              onChange={(n) => upd({ kind: [...n].join(",") })}
              placeholder="Todos os tipos"
            />
            <h5>Origem</h5>
            <div className="frow">
              <Field label="IP ou rede de origem">
                <input value={d.ip} onChange={txt("ip")} placeholder="10.0.0.1 ou 10.0.0.0/24" />
              </Field>
            </div>
          </section>

          {/* Severidade */}
          <section className="fsec">
            <div className="fsec-head">
              <h4>Severidade</h4>
              <div className="seg">
                <button type="button" onClick={() => setSev(new Set())} className={sev.size === 0 ? "on" : ""}>
                  Todas
                </button>
                <button type="button" onClick={() => setSev(range(3))}>
                  Erro ou pior
                </button>
                <button type="button" onClick={() => setSev(range(4))}>
                  Aviso ou pior
                </button>
              </div>
            </div>
            <div className="sevgrid">
              {SEVERITIES.map((s) => (
                <label key={s.n} className={`checkitem ${sev.has(s.n) ? "on" : ""}`}>
                  <input type="checkbox" checked={sev.has(s.n)} onChange={() => toggleSev(s.n)} />
                  <SevBadge n={s.n} />
                  <span className="hint">{s.n}</span>
                </label>
              ))}
            </div>
            <p className="hint">Nenhuma marcada = todas.</p>

            <h5>Facility</h5>
            <MultiSelect
              options={usedFacs.map(({ name, n }) => ({ value: String(n), label: name, hint: String(n) }))}
              selected={facs}
              onChange={(n) => upd({ facility: [...n].sort((a, b) => +a - +b).join(",") })}
              placeholder="Todas as facilities"
            />
          </section>
        </div>

        {/* Conteúdo */}
        <section className="fsec">
          <h4>Mensagem</h4>
          <div className="frow three">
            <Field label="Contém todas estas palavras" hint='Espaço separa palavras; aspas para frase exata ("link down").'>
              <input value={d.q} onChange={txt("q")} placeholder="ex.: pppoe connection" />
            </Field>
            <Field label="Contém pelo menos uma destas" hint="Qualquer uma das palavras já basta.">
              <input value={d.any} onChange={txt("any")} placeholder="ex.: down failed timeout" />
            </Field>
            <Field label="Não contém nenhuma destas" hint="Esconde os logs com qualquer uma delas.">
              <input value={d.not} onChange={txt("not")} placeholder='ex.: keepalive "dhcp offer"' />
            </Field>
          </div>
          <div className="frow four mt">
            <Field label="Programa contém">
              <input value={d.program} onChange={txt("program")} placeholder="ex.: pppoe" />
            </Field>
            <Field label="Programa não contém">
              <input value={d.not_program} onChange={txt("not_program")} placeholder="ex.: dhcp" />
            </Field>
            <Field label="Hostname contém">
              <input value={d.host} onChange={txt("host")} />
            </Field>
            <Field label="Hostname não contém">
              <input value={d.not_host} onChange={txt("not_host")} />
            </Field>
          </div>
        </section>
      </form>
    </Modal>
  );
}
