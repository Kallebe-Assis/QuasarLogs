import { useMemo, useState } from "react";
import { Link, Navigate, useSearchParams } from "react-router-dom";
import { Check as CheckIcon, Pencil, Plus, RefreshCw, ShieldQuestion, Trash2, Router } from "lucide-react";
import { api, Device, fmtDateTime, fmtNumber, KINDS, matchText, timeAgo, UnknownSource } from "../api";
import {
  Alert,
  Check,
  Field,
  Highlight,
  ipKey,
  Loading,
  Modal,
  NoResults,
  SearchBar,
  Spinner,
  useConfirm,
  useIsAdmin,
  useLoad,
  useMeta,
  useSort,
  useRefresh,
  useToast,
} from "../components/ui";

type Form = { ip: string; name: string; description: string; kind: string; vendor: string; enabled: boolean };
const emptyForm: Form = { ip: "", name: "", description: "", kind: "outro", vendor: "", enabled: true };

export default function Devices() {
  const [params, setParams] = useSearchParams();
  const tab = params.get("aba") || "autorizados";
  const go = (t: string) => setParams(t === "autorizados" ? {} : { aba: t });

  return (
    <div className="page">
      <div className="page-head">
        <div>
          <h1>Equipamentos</h1>
          <p>Só os IPs autorizados aqui (whitelist) têm os logs gravados.</p>
        </div>
      </div>
      <div className="tabs">
        <button className={tab === "autorizados" ? "active" : ""} onClick={() => go("autorizados")}>
          <Router size={15} /> Autorizados
        </button>
        <button className={tab === "desconhecidos" ? "active" : ""} onClick={() => go("desconhecidos")}>
          <ShieldQuestion size={15} /> Desconhecidos
        </button>
      </div>
      {tab === "autorizados" && <Authorized />}
      {tab === "desconhecidos" && <Unknown />}
      {tab === "como-configurar" && <Navigate to="/configuracoes/como-configurar" replace />}
    </div>
  );
}

const STATUS: Record<string, string> = { ok: "Recebendo", bad: "Silencioso", warn: "Nunca enviou", off: "Desativado" };

function status(d: Device, silentHours: number): { key: string; cls: string; label: string } {
  if (!d.enabled) return { key: "off", cls: "", label: STATUS.off };
  if (!d.last_log_at) return { key: "warn", cls: "warn", label: STATUS.warn };
  const age = (Date.now() - new Date(d.last_log_at).getTime()) / 3600e3;
  if (age > silentHours) return { key: "bad", cls: "bad", label: STATUS.bad };
  return { key: "ok", cls: "ok", label: STATUS.ok };
}

function Authorized() {
  const isAdmin = useIsAdmin();
  const toast = useToast();
  const { ask, dialog } = useConfirm();
  const { data, error, reload, refresh } = useLoad(() => api.get<Device[]>("/devices"));
  const runRefresh = useRefresh();
  const [params, setParams] = useSearchParams();
  const q = params.get("q") ?? "";
  const fStatus = params.get("status") ?? "";
  const fKind = params.get("tipo") ?? "";
  const fSource = params.get("origem") ?? "";
  // filtros ficam na URL: voltar da tela de logs mantém a pesquisa
  const setP = (k: string, v: string) => {
    const p = new URLSearchParams(params);
    if (v) p.set(k, v);
    else p.delete(k);
    setParams(p, { replace: true });
  };
  const setQ = (v: string) => setP("q", v);
  const clearAll = () => {
    const p = new URLSearchParams();
    if (params.get("aba")) p.set("aba", params.get("aba")!);
    setParams(p, { replace: true });
  };
  const [edit, setEdit] = useState<{ id?: number; form: Form } | null>(null);
  const silentHours = useMeta().meta?.silent_after_hours || 24;

  const filtered = useMemo(
    () =>
      (data ?? []).filter(
        (d) =>
          matchText(q, d.name, d.ip, (d.extra_ips ?? []).join(" "), d.vendor, d.description, d.last_hostname, KINDS[d.kind], d.external_id) &&
          (!fStatus || status(d, silentHours).key === fStatus) &&
          (!fKind || d.kind === fKind) &&
          (!fSource || d.source === fSource),
      ),
    [data, q, fStatus, fKind, fSource, silentHours],
  );
  const { sorted: list, th } = useSort(
    filtered,
    { key: "name", dir: 1 },
    {
      status: (d) => ["bad", "warn", "ok", "off"].indexOf(status(d, silentHours).key),
      name: (d) => d.name.toLowerCase(),
      ip: (d) => ipKey(d.ip),
      kind: (d) => KINDS[d.kind] ?? d.kind,
      source: (d) => d.source,
      last: (d) => (d.last_log_at ? -new Date(d.last_log_at).getTime() : null),
      logs: (d) => -d.logs_24h,
    },
  );
  const counts = useMemo(() => {
    const c: Record<string, number> = {};
    for (const d of data ?? []) {
      const k = status(d, silentHours).key;
      c[k] = (c[k] ?? 0) + 1;
    }
    return c;
  }, [data, silentHours]);

  const toggle = async (d: Device) => {
    try {
      await api.put(`/devices/${d.id}`, { ...d, enabled: !d.enabled });
      toast("ok", d.enabled ? `${d.name} saiu da whitelist` : `${d.name} voltou para a whitelist`);
      reload();
    } catch (e: any) {
      toast("err", e.message);
    }
  };
  const remove = async (d: Device) => {
    if (
      !(await ask(
        <>
          Excluir <b>{d.name}</b> ({d.ip})? Os logs já gravados continuam disponíveis.
        </>,
        true,
      ))
    )
      return;
    try {
      await api.del(`/devices/${d.id}`);
      toast("ok", "Equipamento excluído");
      reload();
    } catch (e: any) {
      toast("err", e.message);
    }
  };

  return (
    <>
      <div className="row between" style={{ marginBottom: 10 }}>
        <div className="btn-row">
          {(["ok", "bad", "warn", "off"] as const).map((k) => (
            <button
              key={k}
              className={`btn sm ${fStatus === k ? "primary" : ""}`}
              onClick={() => setP("status", fStatus === k ? "" : k)}
              title="Filtrar por status"
            >
              <span className={`dot ${k === "off" ? "" : k}`} /> {STATUS[k]} ({counts[k] ?? 0})
            </button>
          ))}
        </div>
        <div className="btn-row">
          <button className="btn" onClick={() => runRefresh(refresh, "Lista de equipamentos atualizada")} title="Atualizar">
            <RefreshCw size={14} />
          </button>
          {isAdmin && (
            <button className="btn primary" onClick={() => setEdit({ form: { ...emptyForm } })}>
              <Plus size={15} /> Adicionar equipamento
            </button>
          )}
        </div>
      </div>
      <SearchBar value={q} onChange={setQ} placeholder="Pesquisar nome, IP, fabricante, hostname..." shown={list.length} total={data?.length ?? 0}>
        <select value={fKind} onChange={(e) => setP("tipo", e.target.value)}>
          <option value="">Todos os tipos</option>
          {Object.entries(KINDS).map(([k, v]) => (
            <option key={k} value={k}>
              {v}
            </option>
          ))}
        </select>
        <select value={fSource} onChange={(e) => setP("origem", e.target.value)}>
          <option value="">Toda origem</option>
          <option value="manual">Manual</option>
          <option value="netquasar">NetQuasar</option>
        </select>
      </SearchBar>
      {error && <Alert kind="bad">{error}</Alert>}
      <div className="card" style={{ padding: 0 }}>
        {!data ? (
          error ? <div className="empty">Não foi possível carregar. Tente atualizar a página.</div> : <Loading />
        ) : data.length === 0 ? (
          <div className="empty">Nenhum equipamento cadastrado. Adicione manualmente ou integre com o NetQuasar.</div>
        ) : list.length === 0 ? (
          <NoResults onClear={clearAll} />
        ) : (
          <div className="table-wrap">
            <table className="tbl">
              <thead>
                <tr>
                  {th("status", "Status")}
                  {th("name", "Equipamento")}
                  {th("ip", "IP")}
                  {th("kind", "Tipo")}
                  {th("source", "Origem")}
                  {th("last", "Último log")}
                  {th("logs", "Logs 24 h", "right")}
                  <th />
                </tr>
              </thead>
              <tbody>
                {list.map((d) => {
                  const st = status(d, silentHours);
                  return (
                    <tr key={d.id} style={{ opacity: d.enabled ? 1 : 0.55 }}>
                      <td className="nowrap">
                        <span className={`dot ${st.cls}`} /> {st.label}
                      </td>
                      <td>
                        <b>
                          <Highlight text={d.name} terms={q.split(/\s+/)} />
                        </b>
                        {(d.description || d.vendor) && <div className="hint">{[d.vendor, d.description].filter(Boolean).join(" · ")}</div>}
                      </td>
                      <td className="mono">
                        <Highlight text={d.ip} terms={q.split(/\s+/)} />
                        {(d.extra_ips?.length ?? 0) > 0 && (
                          <div className="hint" title="IPs extras do NetQuasar: também autorizados a mandar logs por este equipamento">
                            + {d.extra_ips!.join(", ")}
                          </div>
                        )}
                      </td>
                      <td>{KINDS[d.kind] ?? d.kind}</td>
                      <td>{d.source === "netquasar" ? <span className="badge info">NetQuasar</span> : <span className="badge muted">Manual</span>}</td>
                      <td className="nowrap" title={fmtDateTime(d.last_log_at)}>
                        {timeAgo(d.last_log_at)}
                      </td>
                      <td className="right">{fmtNumber(d.logs_24h)}</td>
                      <td className="right nowrap">
                        <Link className="btn ghost sm" to={`/logs?device=${d.id}`}>
                          logs
                        </Link>
                        {isAdmin && (
                          <>
                            <button className="btn ghost sm" title={d.enabled ? "Tirar da whitelist" : "Colocar na whitelist"} onClick={() => toggle(d)}>
                              {d.enabled ? "desativar" : "ativar"}
                            </button>
                            <button
                              className="btn ghost sm"
                              title="Editar"
                              onClick={() =>
                                setEdit({
                                  id: d.id,
                                  form: { ip: d.ip, name: d.name, description: d.description, kind: d.kind, vendor: d.vendor, enabled: d.enabled },
                                })
                              }
                            >
                              <Pencil size={14} />
                            </button>
                            <button className="btn ghost sm danger" title="Excluir" onClick={() => remove(d)}>
                              <Trash2 size={14} />
                            </button>
                          </>
                        )}
                      </td>
                    </tr>
                  );
                })}
              </tbody>
            </table>
          </div>
        )}
      </div>
      {edit && (
        <DeviceModal
          id={edit.id}
          initial={edit.form}
          netquasar={!!data?.find((d) => d.id === edit.id && d.source === "netquasar")}
          onClose={() => setEdit(null)}
          onSaved={() => {
            setEdit(null);
            reload();
          }}
        />
      )}
      {dialog}
    </>
  );
}

function DeviceModal(props: { id?: number; initial: Form; approve?: boolean; netquasar?: boolean; onClose: () => void; onSaved: () => void }) {
  const toast = useToast();
  const [f, setF] = useState<Form>(props.initial);
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState("");
  const set = (k: keyof Form) => (e: React.ChangeEvent<HTMLInputElement | HTMLSelectElement>) => setF({ ...f, [k]: e.target.value });

  const save = async () => {
    setBusy(true);
    setErr("");
    try {
      if (props.approve) await api.post("/devices/unknown/approve", f);
      else if (props.id) await api.put(`/devices/${props.id}`, f);
      else await api.post("/devices", f);
      toast("ok", "Equipamento salvo");
      props.onSaved();
    } catch (e: any) {
      setErr(e.message);
    } finally {
      setBusy(false);
    }
  };

  return (
    <Modal
      title={props.approve ? "Autorizar equipamento" : props.id ? "Editar equipamento" : "Adicionar equipamento"}
      onClose={props.onClose}
      footer={
        <>
          <button className="btn" onClick={props.onClose}>
            Cancelar
          </button>
          <button className="btn primary" onClick={save} disabled={busy || !f.ip}>
            {busy && <Spinner size={14} />} Salvar
          </button>
        </>
      }
    >
      {err && <Alert kind="bad">{err}</Alert>}
      {props.netquasar && <Alert kind="info">Este equipamento vem do NetQuasar: a próxima sincronização pode sobrescrever as alterações feitas aqui.</Alert>}
      <div className="form-grid">
        <Field label="IP de origem dos logs" hint="O IP de onde o equipamento envia o syslog.">
          <input value={f.ip} onChange={set("ip")} placeholder="10.0.0.1" disabled={props.approve} />
        </Field>
        <Field label="Nome">
          <input value={f.name} onChange={set("name")} placeholder="ex.: OLT Centro" autoFocus />
        </Field>
        <Field label="Tipo">
          <select value={f.kind} onChange={set("kind")}>
            {Object.entries(KINDS).map(([k, v]) => (
              <option key={k} value={k}>
                {v}
              </option>
            ))}
          </select>
        </Field>
        <Field label="Fabricante / modelo">
          <input value={f.vendor} onChange={set("vendor")} placeholder="ex.: Huawei MA5800" />
        </Field>
      </div>
      <Field label="Descrição">
        <input value={f.description} onChange={set("description")} />
      </Field>
      {!props.approve && <Check label="Ativo (na whitelist: os logs são gravados)" checked={f.enabled} onChange={(v) => setF({ ...f, enabled: v })} />}
    </Modal>
  );
}

function Unknown() {
  const isAdmin = useIsAdmin();
  const toast = useToast();
  const { data, error, reload, refresh } = useLoad(() => api.get<UnknownSource[]>("/devices/unknown"));
  const runRefresh = useRefresh();
  const [approve, setApprove] = useState<UnknownSource | null>(null);
  const [q, setQ] = useState("");
  const filtered = useMemo(() => (data ?? []).filter((u) => matchText(q, u.ip, u.last_hostname, u.last_message)), [data, q]);
  const { sorted, th } = useSort(
    filtered,
    { key: "last", dir: 1 },
    {
      ip: (u) => ipKey(u.ip),
      host: (u) => u.last_hostname.toLowerCase(),
      hits: (u) => -u.hits,
      last: (u) => -new Date(u.last_seen).getTime(),
    },
  );

  const dismiss = async (u: UnknownSource) => {
    try {
      await api.post("/devices/unknown/dismiss", { ip: u.ip });
      reload();
    } catch (e: any) {
      toast("err", e.message);
    }
  };

  return (
    <>
      <div className="row between" style={{ marginBottom: 12 }}>
        <span className="hint">IPs que enviaram syslog mas não estão autorizados. Os logs deles foram descartados.</span>
        <button className="btn" onClick={() => runRefresh(refresh, "Lista de desconhecidos atualizada")}>
          <RefreshCw size={14} /> Atualizar
        </button>
      </div>
      <SearchBar value={q} onChange={setQ} placeholder="Pesquisar IP, hostname ou mensagem..." shown={sorted.length} total={data?.length ?? 0} />
      {error && <Alert kind="bad">{error}</Alert>}
      <div className="card" style={{ padding: 0 }}>
        {!data ? (
          <Loading />
        ) : data.length === 0 ? (
          <div className="empty">Nenhum IP desconhecido tentou enviar logs.</div>
        ) : sorted.length === 0 ? (
          <NoResults onClear={() => setQ("")} />
        ) : (
          <div className="table-wrap">
            <table className="tbl">
              <thead>
                <tr>
                  {th("ip", "IP")}
                  {th("host", "Hostname")}
                  <th>Última mensagem</th>
                  {th("hits", "Tentativas", "right")}
                  {th("last", "Visto por último")}
                  <th />
                </tr>
              </thead>
              <tbody>
                {sorted.map((u) => (
                  <tr key={u.ip}>
                    <td className="mono">{u.ip}</td>
                    <td>{u.last_hostname || "—"}</td>
                    <td className="mono" style={{ maxWidth: 420, overflow: "hidden", textOverflow: "ellipsis", whiteSpace: "nowrap" }} title={u.last_message}>
                      {u.last_message}
                    </td>
                    <td className="right">{fmtNumber(u.hits)}</td>
                    <td className="nowrap" title={fmtDateTime(u.last_seen)}>
                      {timeAgo(u.last_seen)}
                    </td>
                    <td className="right nowrap">
                      {isAdmin && (
                        <>
                          <button className="btn sm primary" onClick={() => setApprove(u)}>
                            <CheckIcon size={13} /> Autorizar
                          </button>{" "}
                          <button className="btn sm ghost" onClick={() => dismiss(u)}>
                            Descartar
                          </button>
                        </>
                      )}
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        )}
      </div>
      {approve && (
        <DeviceModal
          approve
          initial={{ ...emptyForm, ip: approve.ip, name: approve.last_hostname || approve.ip }}
          onClose={() => setApprove(null)}
          onSaved={() => {
            setApprove(null);
            reload();
          }}
        />
      )}
    </>
  );
}

// Guia exibido em Configurações → Como configurar o equipamento.
export function Guide({ syslog }: { syslog?: { udp_enabled: boolean; udp_port: number; tcp_enabled: boolean; tcp_port: number } }) {
  const { meta } = useMeta();
  const ip = window.location.hostname;
  // portas configuradas em Coleta (o exemplo usa a UDP se estiver ligada, senão a TCP)
  const udp = !syslog || syslog.udp_enabled ? syslog?.udp_port ?? 514 : 0;
  const tcp = syslog?.tcp_enabled ? syslog.tcp_port : syslog ? 0 : 514;
  const port = udp || tcp || 514;
  const portLabel = [udp && `${udp} UDP`, tcp && `${tcp} TCP`].filter(Boolean).join(" ou ") || "514";
  const snippets: { title: string; code: string; note?: string }[] = [
    {
      title: "MikroTik (RouterOS)",
      code: `/system logging action add name=quasarlogs target=remote remote=${ip} remote-port=${port} bsd-syslog=yes syslog-facility=local0
/system logging add topics=info action=quasarlogs
/system logging add topics=warning action=quasarlogs
/system logging add topics=error action=quasarlogs
/system logging add topics=critical action=quasarlogs`,
      note: "Se o MikroTik tiver vários IPs, defina src-address no action com o IP cadastrado aqui.",
    },
    {
      title: "Huawei VRP (switches e roteadores)",
      code: `system-view
info-center enable
info-center loghost ${ip}${port !== 514 ? ` port ${port}` : ""}
info-center loghost source <interface-de-gerência>
commit`,
    },
    {
      title: "Cisco IOS / compatíveis",
      code: `configure terminal
logging host ${ip}${port !== 514 ? ` transport udp port ${port}` : ""}
logging trap informational
logging source-interface <interface-de-gerência>
end`,
    },
    {
      title: "Linux (rsyslog)",
      code: `echo '*.* ${udp ? "@" : "@@"}${ip}:${port}' > /etc/rsyslog.d/90-quasarlogs.conf
systemctl restart rsyslog`,
      note: "Use @@ no lugar de @ para enviar por TCP.",
    },
  ];
  return (
    <div className="card">
      <Alert kind="info">
        Aponte o syslog do equipamento para <b className="mono">{ip}</b>, porta <b>{portLabel}</b>, e cadastre o IP de origem em Autorizados. Os comandos
        abaixo são exemplos: confira no manual do seu modelo (OLTs de cada fabricante têm sintaxe própria).
      </Alert>
      {snippets.map((s) => (
        <div key={s.title} className="mt">
          <h3>{s.title}</h3>
          <pre className="code">{s.code}</pre>
          {s.note && <p className="hint">{s.note}</p>}
        </div>
      ))}
      <p className="hint mt">{meta?.system_name} identifica o equipamento pelo IP de origem do pacote syslog.</p>
    </div>
  );
}
