import { Component, createContext, ErrorInfo, ReactNode, useCallback, useContext, useEffect, useMemo, useState } from "react";
import { AlertTriangle, ArrowDown, ArrowUp, CheckCircle2, Info, Search, X, XCircle } from "lucide-react";
import { Meta, SEVERITIES } from "../api";

// ---------- contexto da sessão ----------

export const MetaContext = createContext<{ meta: Meta | null; reload: () => void }>({ meta: null, reload: () => {} });
export const useMeta = () => useContext(MetaContext);
export const useIsAdmin = () => useMeta().meta?.user.role === "admin";

// ---------- avisos (toasts) ----------

type Toast = { id: number; kind: "ok" | "err" | "info"; text: string };
const ToastContext = createContext<(kind: Toast["kind"], text: string) => void>(() => {});
export const useToast = () => useContext(ToastContext);

export function ToastProvider({ children }: { children: ReactNode }) {
  const [list, setList] = useState<Toast[]>([]);
  const push = useCallback((kind: Toast["kind"], text: string) => {
    const id = Date.now() + Math.random();
    setList((l) => [...l, { id, kind, text }]);
    setTimeout(() => setList((l) => l.filter((t) => t.id !== id)), kind === "err" ? 7000 : 4000);
  }, []);
  return (
    <ToastContext.Provider value={push}>
      {children}
      <div className="toasts">
        {list.map((t) => (
          <div key={t.id} className={`toast ${t.kind}`}>
            {t.text}
          </div>
        ))}
      </div>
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
  return { data, error, loading, reload: () => setTick((t) => t + 1), setData };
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
