import { Component, createContext, ErrorInfo, ReactNode, useCallback, useContext, useEffect, useMemo, useRef, useState } from "react";
import { AlertTriangle, ArrowDown, ArrowUp, CheckCircle2, ChevronDown, Info, Search, X, XCircle } from "lucide-react";
import { Meta, SEVERITIES } from "../api";

// ---------- contexto da sessão ----------

export const MetaContext = createContext<{ meta: Meta | null; reload: () => void }>({ meta: null, reload: () => {} });
export const useMeta = () => useContext(MetaContext);
export const useIsAdmin = () => useMeta().meta?.user.role === "admin";

// ---------- avisos (toasts) ----------

type Toast = { id: number; kind: "ok" | "err" | "info"; text: string };
const ToastContext = createContext<(kind: Toast["kind"], text: string) => void>(() => {});
export const useToast = () => useContext(ToastContext);

// «Atualizar» com retorno visível: spinner no meio da tela com o fundo borrado por pelo menos 2 s e um aviso no
// canto dizendo se deu certo. Uso: const refresh = useRefresh(); refresh(() => carregar(), "Serviços atualizados")
type RefreshFn = <T>(fn: () => Promise<T>, okText?: string | ((r: T) => string)) => Promise<boolean>;
const RefreshContext = createContext<RefreshFn>(async (fn) => (await fn(), true));
export const useRefresh = () => useContext(RefreshContext);
const MIN_REFRESH_MS = 2000;

export function ToastProvider({ children }: { children: ReactNode }) {
  const [list, setList] = useState<Toast[]>([]);
  const push = useCallback((kind: Toast["kind"], text: string) => {
    const id = Date.now() + Math.random();
    setList((l) => [...l, { id, kind, text }]);
    setTimeout(() => setList((l) => l.filter((t) => t.id !== id)), kind === "err" ? 7000 : 4000);
  }, []);
  const [busy, setBusy] = useState(0);
  const refresh = useCallback<RefreshFn>(
    async (fn, okText) => {
      setBusy((n) => n + 1);
      const min = new Promise((r) => setTimeout(r, MIN_REFRESH_MS));
      try {
        const [r] = await Promise.all([fn(), min]);
        push("ok", typeof okText === "function" ? okText(r) : okText || "Dados atualizados");
        return true;
      } catch (e: any) {
        await min;
        push("err", e?.message ? `Não deu para atualizar: ${e.message}` : "Não deu para atualizar");
        return false;
      } finally {
        setBusy((n) => n - 1);
      }
    },
    [push],
  );
  return (
    <ToastContext.Provider value={push}>
      <RefreshContext.Provider value={refresh}>
      {children}
      {busy > 0 && (
        <div className="busy-overlay" role="status" aria-live="polite">
          <div className="busy-box">
            <Spinner size={34} />
            <span>Atualizando…</span>
          </div>
        </div>
      )}
      <div className="toasts">
        {list.map((t) => (
          <div key={t.id} className={`toast ${t.kind}`}>
            {t.text}
          </div>
        ))}
      </div>
      </RefreshContext.Provider>
    </ToastContext.Provider>
  );
}

// ---------- peças ----------

export function Modal(props: { title: string; onClose: () => void; children: ReactNode; footer?: ReactNode; wide?: boolean; width?: number }) {
  useEffect(() => {
    const h = (e: KeyboardEvent) => e.key === "Escape" && props.onClose();
    window.addEventListener("keydown", h);
    return () => window.removeEventListener("keydown", h);
  }, [props.onClose]);
  return (
    <div className="modal-back" onMouseDown={(e) => e.target === e.currentTarget && props.onClose()}>
      <div className="modal" role="dialog" aria-modal="true" aria-label={props.title} style={props.width ? { width: `min(${props.width}px, 100%)` } : props.wide ? { width: "min(760px, 100%)" } : undefined}>
        <header>
          <h3>{props.title}</h3>
          <button className="btn ghost sm" onClick={props.onClose} aria-label="Fechar">
            <X size={16} />
          </button>
        </header>
        <div className="body">{props.children}</div>
        {props.footer && <footer>{props.footer}</footer>}
      </div>
    </div>
  );
}

export function Alert({ kind, children }: { kind: "info" | "warn" | "bad" | "ok"; children: ReactNode }) {
  const Icon = kind === "ok" ? CheckCircle2 : kind === "bad" ? XCircle : kind === "warn" ? AlertTriangle : Info;
  return (
    <div className={`alert ${kind}`}>
      <Icon size={16} />
      <div>{children}</div>
    </div>
  );
}

// Spinner: anel com degradê girando (botões e textos).
export function Spinner({ size = 16 }: { size?: number }) {
  return <span className="ql-spin" style={{ width: size, height: size }} aria-label="carregando" role="status" />;
}

// Loading: carregamento de tela/lista — órbita com núcleo pulsando e texto.
export function Loading({ label = "Carregando…", compact = false }: { label?: string; compact?: boolean }) {
  return (
    <div className={`ql-loading ${compact ? "compact" : ""}`} role="status">
      <div className="ql-orbit">
        <span className="ring r1" />
        <span className="ring r2" />
        <span className="core" />
      </div>
      {label && <span className="ql-loading-label">{label}</span>}
    </div>
  );
}

// LoadBar: faixa fina animada no topo de um cartão enquanto ele atualiza.
export function LoadBar({ active }: { active: boolean }) {
  return <div className={`ql-loadbar ${active ? "on" : ""}`} />;
}

export function SevBadge({ n }: { n: number }) {
  const s = SEVERITIES[n] ?? SEVERITIES[6];
  return <span className={`sev s${s.n}`}>{s.key}</span>;
}

// Field: rótulo + campo. Com plain, vira <div> (para conteúdo com botões: num <label>, clicar no texto
// aciona o primeiro botão de dentro).
export function Field(props: { label: ReactNode; hint?: ReactNode; children: ReactNode; plain?: boolean }) {
  const Tag = props.plain ? "div" : "label";
  return (
    <Tag className="field">
      <span>{props.label}</span>
      {props.children}
      {props.hint && <small>{props.hint}</small>}
    </Tag>
  );
}

export function Check(props: { label: ReactNode; checked: boolean; onChange: (v: boolean) => void; disabled?: boolean }) {
  return (
    <label className="check">
      <input type="checkbox" checked={props.checked} disabled={props.disabled} onChange={(e) => props.onChange(e.target.checked)} />
      <span>{props.label}</span>
    </label>
  );
}

// Confirmação simples com texto; devolve uma promessa resolvida com true/false.
export function useConfirm() {
  const [state, setState] = useState<{ text: ReactNode; danger?: boolean; resolve: (v: boolean) => void } | null>(null);
  const ask = (text: ReactNode, danger = false) => new Promise<boolean>((resolve) => setState({ text, danger, resolve }));
  const close = (v: boolean) => {
    state?.resolve(v);
    setState(null);
  };
  const dialog = state ? (
    <Modal
      title="Confirmar"
      onClose={() => close(false)}
      footer={
        <>
          <button className="btn" onClick={() => close(false)}>
            Cancelar
          </button>
          <button className={`btn ${state.danger ? "danger solid" : "primary"}`} onClick={() => close(true)}>
            Confirmar
          </button>
        </>
      }
    >
      {state.text}
    </Modal>
  ) : null;
  return { ask, dialog };
}

// Carrega dados de uma função assíncrona, com recarga manual.
export function useLoad<T>(fn: () => Promise<T>, deps: unknown[] = []) {
  const [data, setData] = useState<T | null>(null);
  const [error, setError] = useState<string>("");
  const [loading, setLoading] = useState(true);
  const [tick, setTick] = useState(0);
  useEffect(() => {
    let alive = true;
    setLoading(true);
    fn()
      .then((d) => alive && (setData(d), setError("")))
      .catch((e) => alive && setError(e.message))
      .finally(() => alive && setLoading(false));
    return () => {
      alive = false;
    };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [...deps, tick]);
  // refresh: busca de novo e devolve a promessa (para o useRefresh mostrar sucesso ou erro)
  const refresh = async () => {
    const d = await fn();
    setData(d);
    setError("");
    return d;
  };
  return { data, error, loading, reload: () => setTick((t) => t + 1), refresh, setData };
}

// ---------- proteção contra erro de renderização ----------

export class ErrorBoundary extends Component<{ children: ReactNode; resetKey?: string }, { error: Error | null }> {
  state = { error: null as Error | null };
  static getDerivedStateFromError(error: Error) {
    return { error };
  }
  componentDidCatch(error: Error, info: ErrorInfo) {
    console.error(error, info);
  }
  componentDidUpdate(prev: { resetKey?: string }) {
    if (prev.resetKey !== this.props.resetKey && this.state.error) this.setState({ error: null });
  }
  render() {
    if (this.state.error)
      return (
        <div className="page">
          <Alert kind="bad">Esta tela encontrou um erro: {this.state.error.message}. Recarregue a página; se continuar, informe o suporte.</Alert>
        </div>
      );
    return this.props.children;
  }
}

// Barra de pesquisa das listas: campo de texto + filtros extras + contagem "x de y".
export function SearchBar(props: { value: string; onChange: (v: string) => void; placeholder?: string; shown: number; total: number; children?: ReactNode }) {
  return (
    <div className="searchbar">
      <div className="searchbox">
        <Search size={14} />
        <input value={props.value} onChange={(e) => props.onChange(e.target.value)} placeholder={props.placeholder ?? "Pesquisar..."} />
        {props.value && (
          <button type="button" className="clear" onClick={() => props.onChange("")} title="Limpar pesquisa">
            <X size={14} />
          </button>
        )}
      </div>
      {props.children}
      <span className="muted small count">{props.shown === props.total ? `${props.total} item(ns)` : `${props.shown} de ${props.total}`}</span>
    </div>
  );
}

// Destaca os termos pesquisados dentro de um texto.
export function Highlight({ text, terms }: { text: string; terms: string[] }) {
  const t = terms.map((x) => x.trim()).filter((x) => x.length > 0);
  if (!t.length || !text) return <>{text}</>;
  const esc = t.map((x) => x.replace(/[.*+?^${}()|[\]\\]/g, "\\$&"));
  const parts = text.split(new RegExp(`(${esc.join("|")})`, "gi"));
  return <>{parts.map((p, i) => (i % 2 === 1 ? <mark key={i}>{p}</mark> : p))}</>;
}

// Mensagem padrão quando a pesquisa não acha nada.
export function NoResults({ onClear }: { onClear: () => void }) {
  return (
    <div className="empty">
      Nada encontrado com esses filtros.{" "}
      <button className="linkbtn" onClick={onClear}>
        Limpar filtros
      </button>
    </div>
  );
}

// Ordenação por coluna: clique no título alterna crescente/decrescente.
export function useSort<T>(rows: T[], initial: { key: string; dir: 1 | -1 }, getters: Record<string, (r: T) => string | number | null | undefined>) {
  const [sort, setSort] = useState(initial);
  const sorted = useMemo(() => {
    const g = getters[sort.key];
    if (!g) return rows;
    return [...rows].sort((a, b) => {
      const x = g(a);
      const y = g(b);
      if (x === y) return 0;
      if (x === null || x === undefined || x === "") return 1; // vazios sempre no fim
      if (y === null || y === undefined || y === "") return -1;
      const c = typeof x === "number" && typeof y === "number" ? x - y : String(x).localeCompare(String(y), "pt-BR", { numeric: true });
      return c * sort.dir;
    });
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [rows, sort]);
  const th = (key: string, label: ReactNode, className = "") => (
    <th
      className={`sort ${className}`}
      onClick={() => setSort(sort.key === key ? { key, dir: sort.dir === 1 ? -1 : 1 } : { key, dir: 1 })}
      title="Clique para ordenar"
    >
      {label} {sort.key === key && (sort.dir === 1 ? <ArrowUp size={12} /> : <ArrowDown size={12} />)}
    </th>
  );
  return { sorted, th };
}

// ordena IPs numericamente (10.0.0.9 antes de 10.0.0.10)
export function ipKey(ip: string): string {
  if (ip.includes(":")) return "z" + ip;
  return ip
    .split("/")[0]
    .split(".")
    .map((n) => n.padStart(3, "0"))
    .join(".");
}

// ---------- data e hora sempre em 24 h ----------
// O <input type="datetime-local"> segue o idioma do navegador (12 h com AM/PM em navegadores em inglês).
// Aqui a data usa o calendário do navegador e a hora é digitada como HH:MM:SS (24 h).
// value/onChange no mesmo formato do datetime-local: "AAAA-MM-DDTHH:MM:SS".
export function DateTime24({ value, onChange, seconds = true }: { value: string; onChange: (v: string) => void; seconds?: boolean }) {
  const [date, time] = (value || "").split("T");
  const norm = (t: string) => (t || "").slice(0, seconds ? 8 : 5);
  const [txt, setTxt] = useState(norm(time));
  const typed = useRef<string | null>(null); // hora que acabou de sair daqui (não reescreve o que está sendo digitado)
  useEffect(() => {
    if (typed.current !== null && typed.current === time) return;
    typed.current = null;
    setTxt(norm(time));
  }, [time]); // eslint-disable-line react-hooks/exhaustive-deps
  const re = seconds ? /^([01]\d|2[0-3]):[0-5]\d(:[0-5]\d)?$/ : /^([01]\d|2[0-3]):[0-5]\d$/;
  const valid = re.test(txt) || (txt === "" && !date);
  const emit = (d: string, t: string) => {
    if (!d) return onChange("");
    const full = t.length === 5 && seconds ? `${t}:00` : t || (seconds ? "00:00:00" : "00:00");
    typed.current = full;
    onChange(`${d}T${full}`);
  };
  const typeTime = (raw: string) => {
    // aceita só dígitos e ":"; põe os ":" sozinho (1430 → 14:30)
    let v = raw.replace(/[^\d:]/g, "");
    if (!v.includes(":")) v = v.replace(/^(\d{2})(\d{1,2})?(\d{1,2})?$/, (_, a, b, c) => [a, b, c].filter(Boolean).join(":"));
    v = v.slice(0, seconds ? 8 : 5);
    setTxt(v);
    if (re.test(v)) emit(date || "", v);
  };
  return (
    <div className="dt24">
      <input type="date" value={date || ""} onChange={(e) => emit(e.target.value, re.test(txt) ? txt : "")} />
      <input
        className={`dt24-time ${valid ? "" : "invalid"}`}
        value={txt}
        onChange={(e) => typeTime(e.target.value)}
        onBlur={() => !re.test(txt) && setTxt(norm(time))} // hora incompleta: volta para a que está valendo
        placeholder={seconds ? "HH:MM:SS" : "HH:MM"}
        inputMode="numeric"
        title="Hora no formato 24 h (00:00 a 23:59)"
        aria-label="Hora (24 h)"
      />
    </div>
  );
}

// ---------- menu de múltipla escolha ----------
// Botão que abre uma lista com caixas de marcar (em vez de mostrar todas as opções na tela).
export function MultiSelect({
  options,
  selected,
  onChange,
  placeholder = "Todos",
}: {
  options: { value: string; label: string; hint?: string }[];
  selected: Set<string>;
  onChange: (s: Set<string>) => void;
  placeholder?: string;
}) {
  const [open, setOpen] = useState(false);
  const [pos, setPos] = useState<React.CSSProperties>({});
  const ref = useRef<HTMLDivElement>(null);
  const toggleOpen = () => {
    if (!open && ref.current) {
      // posição fixa na tela: não fica escondida dentro da área com rolagem do modal
      const r = ref.current.getBoundingClientRect();
      const up = window.innerHeight - r.bottom < 300 && r.top > window.innerHeight - r.bottom;
      setPos({ position: "fixed", left: r.left, width: Math.max(r.width, 220), ...(up ? { bottom: window.innerHeight - r.top + 4 } : { top: r.bottom + 4 }) });
    }
    setOpen(!open);
  };
  useEffect(() => {
    if (!open) return;
    const close = (e: MouseEvent) => ref.current && !ref.current.contains(e.target as Node) && setOpen(false);
    const esc = (e: KeyboardEvent) => e.key === "Escape" && (e.stopPropagation(), setOpen(false));
    // rolar a página/modal tiraria o menu do lugar: fecha (rolar a própria lista não conta)
    const scroll = (e: Event) => ref.current && !ref.current.contains(e.target as Node) && setOpen(false);
    document.addEventListener("mousedown", close);
    document.addEventListener("keydown", esc, true);
    document.addEventListener("scroll", scroll, true);
    window.addEventListener("resize", () => setOpen(false), { once: true });
    return () => {
      document.removeEventListener("mousedown", close);
      document.removeEventListener("keydown", esc, true);
      document.removeEventListener("scroll", scroll, true);
    };
  }, [open]);
  const names = options.filter((o) => selected.has(o.value)).map((o) => o.label);
  const label = names.length === 0 ? placeholder : names.length <= 2 ? names.join(", ") : `${names.slice(0, 2).join(", ")} +${names.length - 2}`;
  const flip = (v: string) => {
    const n = new Set(selected);
    n.has(v) ? n.delete(v) : n.add(v);
    onChange(n);
  };
  return (
    <div className="msel" ref={ref}>
      <button type="button" className={`msel-btn ${names.length ? "has" : ""}`} onClick={toggleOpen} aria-expanded={open}>
        <span className="msel-label">{label}</span>
        <ChevronDown size={13} />
      </button>
      {open && (
        <div className="msel-pop" style={pos}>
          <div className="msel-head">
            <span className="hint">{names.length ? `${names.length} marcado(s)` : "Nenhum marcado = todos"}</span>
            {names.length > 0 && (
              <button type="button" className="linkbtn" onClick={() => onChange(new Set())}>
                limpar
              </button>
            )}
          </div>
          <div className="msel-list">
            {options.map((o) => (
              <label key={o.value} className="checkitem">
                <input type="checkbox" checked={selected.has(o.value)} onChange={() => flip(o.value)} />
                <span>{o.label}</span>
                {o.hint && <span className="hint">{o.hint}</span>}
              </label>
            ))}
          </div>
        </div>
      )}
    </div>
  );
}
