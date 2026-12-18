import { useEffect, useMemo, useRef, useState } from "react";
import { NavLink, Navigate, Route, Routes } from "react-router-dom";
import {
  BookOpen,
  Copy,
  Download,
  Eye,
  Globe,
  HardDrive,
  Link2,
  Network,
  RefreshCw,
  Save,
  Server,
  SlidersHorizontal,
  Users,
  Radio,
  DatabaseBackup,
} from "lucide-react";
import {
  api,
  copyText,
  fmtBytes,
  fmtDateTime,
  fmtNumber,
  IngestStats,
  LicenseStatus,
  matchText,
  Settings as S,
  SettingsResponse,
} from "../api";
import {
  Alert,
  Check,
  Field,
  Highlight,
  Loading,
  NoResults,
  SearchBar,
  Spinner,
  useConfirm,
  useLoad,
  useMeta,
  useRefresh,
  useToast,
} from "../components/ui";
import { UsersTab } from "./Users";
import { Guide } from "./Devices";
import { BackupTab } from "./BackupTab";

const TABS = [
  { path: "geral", label: "Geral", icon: SlidersHorizontal },
  { path: "coleta", label: "Coleta (Syslog)", icon: Radio },
  { path: "retencao", label: "Retenção", icon: HardDrive },
  { path: "integracao", label: "Integração NetQuasar", icon: Link2 },
  {
    path: "como-configurar",
    label: "Como configurar o equipamento",
    icon: BookOpen,
  },
  { path: "rede", label: "Rede", icon: Network },
  { path: "usuarios", label: "Usuários", icon: Users },
  { path: "backup", label: "Backup", icon: DatabaseBackup },
  { path: "sistema", label: "Sistema", icon: Server },
];

const TZ_FIXOS = [
  "America/Sao_Paulo",
  "America/Manaus",
  "America/Cuiaba",
  "America/Porto_Velho",
  "America/Rio_Branco",
  "America/Belem",
  "America/Fortaleza",
  "America/Recife",
  "America/Bahia",
  "America/Noronha",
  "UTC",
];

export default function Settings() {
  const { data, error, reload, setData } = useLoad(() =>
    api.get<SettingsResponse>("/settings"),
  );
  return (
    <div className="page">
      <div className="page-head">
        <div>
          <h1>Configurações</h1>
          <p>Tudo o que dá para ajustar sem abrir a linha de comando.</p>
        </div>
      </div>
      <div className="tabs">
        {TABS.map((t) => (
          <NavLink key={t.path} to={`/configuracoes/${t.path}`}>
            <t.icon size={15} /> {t.label}
          </NavLink>
        ))}
      </div>
      {error && <Alert kind="bad">{error}</Alert>}
      {!data ? (
        error ? null : (
          <Loading />
        )
      ) : (
        <Routes>
          <Route index element={<Navigate to="geral" replace />} />
          <Route path="geral" element={<General s={data} onSaved={reload} />} />
          <Route
            path="coleta"
            element={<Collect s={data} onSaved={reload} />}
          />
          <Route
            path="retencao"
            element={<Retention s={data} onSaved={reload} />}
          />
          <Route
            path="integracao"
            element={
              <Integration s={data} onSaved={reload} setData={setData} />
            }
          />
          <Route
            path="como-configurar"
            element={<Guide syslog={data.settings.syslog} />}
          />
          <Route path="rede" element={<NetworkTab />} />
          <Route path="usuarios" element={<UsersTab />} />
          <Route path="backup" element={<BackupTab />} />
          <Route path="sistema" element={<SystemTab />} />
          <Route path="*" element={<Navigate to="geral" replace />} />
        </Routes>
      )}
    </div>
  );
}

type TabProps = { s: SettingsResponse; onSaved: () => void };

function useSave<T>(path: string, onSaved: () => void) {
  const toast = useToast();
  const [busy, setBusy] = useState(false);
  const save = async (body: T) => {
    setBusy(true);
    try {
      const r = await api.put<any>(path, body);
      toast("ok", "Configuração salva");
      onSaved();
      return r;
    } catch (e: any) {
      toast("err", e.message);
      return null;
    } finally {
      setBusy(false);
    }
  };
  return { busy, save };
}

function SaveButton({ busy, onClick }: { busy: boolean; onClick: () => void }) {
  return (
    <button className="btn primary" onClick={onClick} disabled={busy}>
      {busy ? <Spinner size={14} /> : <Save size={14} />} Salvar
    </button>
  );
}

// ---------------- Geral ----------------

function General({ s, onSaved }: TabProps) {
  const { reload } = useMeta();
  const [f, setF] = useState<S["general"]>(s.settings.general);
  const { busy, save } = useSave<S["general"]>("/settings/general", () => {
    onSaved();
    reload();
  });
  return (
    <div className="card">
      <div className="form-grid">
        <Field
          label="Nome do sistema"
          hint="Aparece no menu e no título da página."
        >
          <input
            value={f.system_name}
            onChange={(e) => setF({ ...f, system_name: e.target.value })}
          />
        </Field>
        <Field
          label="URL pública (domínio)"
          hint="Endereço pelo qual o sistema é acessado, ex.: https://logs.seuprovedor.com.br. Usada para montar a URL do webhook."
        >
          <input
            value={f.public_url}
            onChange={(e) => setF({ ...f, public_url: e.target.value })}
            placeholder="https://logs.seuprovedor.com.br"
          />
        </Field>
        <Field
          label="Fuso horário"
          hint="Usado para mostrar datas e na exportação."
        >
          <select
            value={f.timezone}
            onChange={(e) => setF({ ...f, timezone: e.target.value })}
          >
            {/* fuso salvo fora da lista (versão antiga, API) continua aparecendo selecionado */}
            {TZ_FIXOS.concat(
              f.timezone && !TZ_FIXOS.includes(f.timezone) ? [f.timezone] : [],
            ).map((z) => (
              <option key={z}>{z}</option>
            ))}
          </select>
        </Field>
        <Field
          label="Considerar silencioso após (horas)"
          hint="Equipamento ativo sem enviar logs há mais tempo que isso aparece como silencioso."
        >
          <input
            type="number"
            min={1}
            max={720}
            value={f.silent_after_hours}
            onChange={(e) =>
              setF({ ...f, silent_after_hours: Number(e.target.value) })
            }
          />
        </Field>
      </div>
      <SaveButton busy={busy} onClick={() => save(f)} />
    </div>
  );
}

// ---------------- Coleta ----------------

function Collect({ s, onSaved }: TabProps) {
  const toast = useToast();
  const [f, setF] = useState<S["syslog"]>(s.settings.syslog);
  const [busy, setBusy] = useState(false);
  const [result, setResult] = useState<{
    kind: "ok" | "bad";
    text: string;
  } | null>(null);
  const ip = window.location.hostname;

  const save = async () => {
    setBusy(true);
    setResult(null);
    try {
      const r = await api.put<any>("/settings/syslog", f);
      if (r.rsyslog_error)
        setResult({
          kind: "bad",
          text: "Salvo, mas o rsyslog não aceitou: " + r.rsyslog_error,
        });
      else if (r.rsyslog_applied)
        setResult({ kind: "ok", text: "Salvo e aplicado no rsyslog." });
      else toast("ok", "Configuração salva");
      onSaved();
    } catch (e: any) {
      toast("err", e.message);
    } finally {
      setBusy(false);
    }
  };
  const apply = async () => {
    setBusy(true);
    try {
      await api.post("/system/rsyslog/apply");
      setResult({ kind: "ok", text: "Configuração aplicada no rsyslog." });
      onSaved();
    } catch (e: any) {
      setResult({ kind: "bad", text: e.message });
    } finally {
      setBusy(false);
    }
  };

  return (
    <>
      {!s.rsyslog.helper_available && (
        <Alert kind="warn">
          Este ambiente não tem o helper do sistema instalado: as portas são
          salvas, mas não são aplicadas no rsyslog.
        </Alert>
      )}
      {s.rsyslog.helper_available && !s.rsyslog.in_sync && (
        <Alert kind="warn">
          O arquivo do rsyslog está diferente das configurações salvas.{" "}
          <button className="btn sm" onClick={apply} disabled={busy}>
            Aplicar agora
          </button>
        </Alert>
      )}
      {result && <Alert kind={result.kind}>{result.text}</Alert>}
      <div className="card">
        <h2>Portas de recebimento</h2>
        <div className="form-grid">
          <div>
            <Check
              label="Receber por UDP (o padrão da maioria dos equipamentos)"
              checked={f.udp_enabled}
              onChange={(v) => setF({ ...f, udp_enabled: v })}
            />
            <Field label="Porta UDP">
              <input
                type="number"
                value={f.udp_port}
                disabled={!f.udp_enabled}
                onChange={(e) =>
                  setF({ ...f, udp_port: Number(e.target.value) })
                }
              />
            </Field>
          </div>
          <div>
            <Check
              label="Receber por TCP"
              checked={f.tcp_enabled}
              onChange={(v) => setF({ ...f, tcp_enabled: v })}
            />
            <Field label="Porta TCP">
              <input
                type="number"
                value={f.tcp_port}
                disabled={!f.tcp_enabled}
                onChange={(e) =>
                  setF({ ...f, tcp_port: Number(e.target.value) })
                }
              />
            </Field>
          </div>
        </div>
        <h2 className="mt">Segurança</h2>
        <Check
          label={
            <>
              <b>Whitelist ativa</b> — grava só os logs de equipamentos
              autorizados (recomendado)
            </>
          }
          checked={f.whitelist_enabled}
          onChange={(v) => setF({ ...f, whitelist_enabled: v })}
        />
        {!f.whitelist_enabled && (
          <Alert kind="warn">
            Com a whitelist desligada, qualquer IP que enviar syslog para este
            servidor terá os logs gravados.
          </Alert>
        )}
        <p className="hint">
          Os equipamentos devem enviar para <b className="mono">{ip}</b>. Ao
          salvar com portas diferentes, o rsyslog é reconfigurado e reiniciado
          na hora (a configuração é validada antes; se der erro, a anterior é
          mantida).
        </p>
        <SaveButton busy={busy} onClick={save} />
      </div>
    </>
  );
}

// ---------------- Retenção ----------------

function Retention({ s, onSaved }: TabProps) {
  const toast = useToast();
  const [f, setF] = useState<S["retention"]>(s.settings.retention);
  const { busy, save } = useSave<S["retention"]>(
    "/settings/retention",
    onSaved,
  );
  const sys = useLoad(() => api.get<any>("/system"));
  const [running, setRunning] = useState(false);

  const run = async () => {
    setRunning(true);
    try {
      const r = await api.post<any>("/system/maintenance");
      const n = (r.dropped?.length ?? 0) + (r.disk_dropped?.length ?? 0);
      toast(
        r.error ? "err" : "ok",
        r.error ? r.error : n ? `${n} dia(s) apagado(s)` : "Nada para apagar",
      );
      sys.reload();
    } catch (e: any) {
      toast("err", e.message);
    } finally {
      setRunning(false);
    }
  };

  const parts: {
    name: string;
    day: string;
    bytes: number;
    rows_estimate: number;
  }[] = sys.data?.partitions ?? [];
  return (
    <>
      <div className="card">
        <div className="form-grid">
          <Field
            label="Guardar logs por (dias)"
            hint="Os dias mais antigos que isso são apagados automaticamente (a cada 10 min)."
          >
            <input
              type="number"
              min={1}
              max={3650}
              value={f.days}
              onChange={(e) => setF({ ...f, days: Number(e.target.value) })}
            />
          </Field>
          <Field
            label="Limite de uso do disco (%)"
            hint="Se o disco passar disso, os dias mais antigos são apagados antes do prazo, para o servidor não travar."
          >
            <input
              type="number"
              min={50}
              max={98}
              value={f.max_disk_percent}
              onChange={(e) =>
                setF({ ...f, max_disk_percent: Number(e.target.value) })
              }
            />
          </Field>
        </div>
        <div className="btn-row">
          <SaveButton busy={busy} onClick={() => save(f)} />
          <button className="btn" onClick={run} disabled={running}>
            {running ? <Spinner size={14} /> : <RefreshCw size={14} />} Executar
            limpeza agora
          </button>
        </div>
      </div>
      <div className="card">
        <div className="row between">
          <h2>Dias armazenados</h2>
          {sys.data && (
            <span className="hint">
              Disco:{" "}
              {sys.data.disk.percent >= 0
                ? `${sys.data.disk.percent.toFixed(0)}% usado`
                : "—"}{" "}
              · livre {fmtBytes(sys.data.disk.free)} · banco{" "}
              {fmtBytes(sys.data.db_size)}
            </span>
          )}
        </div>
        {!sys.data ? (
          <Loading />
        ) : (
          <div
            className="table-wrap"
            style={{ maxHeight: 360, overflow: "auto" }}
          >
            <table className="tbl">
              <thead>
                <tr>
                  <th>Dia (UTC)</th>
                  <th className="right">Logs (estimativa)</th>
                  <th className="right">Tamanho</th>
                </tr>
              </thead>
              <tbody>
                {[...parts].reverse().map((p) => (
                  <tr key={p.name}>
                    <td>{p.day.split("-").reverse().join("/")}</td>
                    <td className="right">{fmtNumber(p.rows_estimate)}</td>
                    <td className="right">{fmtBytes(p.bytes)}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        )}
      </div>
    </>
  );
}

// ---------------- Integração NetQuasar ----------------

function Integration({
  s,
  onSaved,
  setData,
}: TabProps & { setData: (d: SettingsResponse) => void }) {
  const toast = useToast();
  const runRefresh = useRefresh();
  const { ask, dialog } = useConfirm();
  const [f, setF] = useState<S["netquasar"]>(s.settings.netquasar);
  const [ips, setIps] = useState(
    (s.settings.netquasar.allowed_ips ?? []).join("\n"),
  );
  const [secret, setSecret] = useState(s.settings.netquasar.secret);
  const { busy, save } = useSave<S["netquasar"]>(
    "/settings/netquasar",
    onSaved,
  );
  const deliveries = useLoad(() =>
    api.get<any[]>("/settings/netquasar/deliveries"),
  );
  const [pulling, setPulling] = useState(false);
  const pullNow = async () => {
    setPulling(true);
    try {
      const r = await api.post<{
        created: number;
        updated: number;
        disabled: number;
        skipped: number;
        errors: string[];
      }>("/settings/netquasar/pull");
      toast(
        r.errors.length ? "err" : "ok",
        `Importado: ${r.created} novos, ${r.updated} atualizados, ${r.disabled} desativados` +
          (r.skipped ? `, ${r.skipped} sem IP` : "") +
          (r.errors.length
            ? ` — ${r.errors.length} com erro (veja Últimos recebimentos)`
            : ""),
      );
    } catch (e: any) {
      toast("err", e?.message ?? String(e));
    } finally {
      setPulling(false);
      deliveries.reload();
    }
  };
  const [dq, setDq] = useState("");
  const [dRes, setDRes] = useState("");
  const dList = useMemo(
    () =>
      (deliveries.data ?? []).filter(
        (d) =>
          matchText(dq, d.event, d.remote_ip, d.error) &&
          (!dRes || String(d.ok) === dRes),
      ),
    [deliveries.data, dq, dRes],
  );

  const copy = (t: string) =>
    copyText(t).then((ok) =>
      ok
        ? toast("ok", "Copiado")
        : toast("err", "Não foi possível copiar: selecione e copie à mão"),
    );
  const reveal = async () => {
    try {
      const r = await api.get<SettingsResponse>("/settings?reveal=1");
      setSecret(r.settings.netquasar.secret);
    } catch (e: any) {
      toast("err", e.message);
    }
  };
  const rotate = async () => {
    if (
      !(await ask(
        "Gerar um segredo novo? O NetQuasar vai parar de sincronizar até você cadastrar o segredo novo nele.",
        true,
      ))
    )
      return;
    try {
      const r = await api.post<{ secret: string }>(
        "/settings/netquasar/secret",
      );
      setSecret(r.secret);
      setData({
        ...s,
        settings: {
          ...s.settings,
          netquasar: { ...s.settings.netquasar, secret: r.secret },
        },
      });
      toast("ok", "Segredo novo gerado");
    } catch (e: any) {
      toast("err", e.message);
    }
  };

  return (
    <>
      <div className="card">
        <h2>Dados para cadastrar no NetQuasar</h2>
        <ol className="steps hint">
          <li>
            No NetQuasar: <b>Integrações → Webhook de equipamentos → Novo</b>{" "}
            (ou Equipamentos → ⋮ → Webhook de equipamentos).
          </li>
          <li>
            Nome «Quasar Logs», cole a <b>URL do webhook</b> e o <b>segredo</b>{" "}
            abaixo. Deixe os 3 eventos marcados.
          </li>
          <li>
            Opcional: em <b>Categorias</b>, marque só os tipos que mandam syslog
            (OLT, Mikrotik, Concentrador, Switch, Appliance…). Nenhuma marcada =
            todos.
          </li>
          <li>
            Clique em <b>Testar</b> e depois em <b>Sincronizar tudo</b>. Só
            equipamentos com modo operacional <b>Ativo</b> entram na whitelist;
            os IPs extras do equipamento também são autorizados.
          </li>
        </ol>
        <Field label="URL do webhook" plain>
          <div className="secret">
            <code>{s.webhook_url}</code>
            <button className="btn sm" onClick={() => copy(s.webhook_url)}>
              <Copy size={13} />
            </button>
          </div>
        </Field>
        {!s.settings.general.public_url && (
          <Alert kind="info">
            A URL acima usa o endereço que você está acessando agora. Se o
            NetQuasar chega por outro domínio/IP, defina a URL pública em Geral.
          </Alert>
        )}
        <Field
          plain
          label="Segredo de assinatura (HMAC)"
          hint="O NetQuasar assina cada envio com este segredo; envios sem assinatura válida são recusados."
        >
          <div className="secret">
            <code>{secret}</code>
            <button className="btn sm" onClick={reveal} title="Mostrar">
              <Eye size={13} />
            </button>
            <button
              className="btn sm"
              onClick={() => copy(secret)}
              disabled={secret.includes("•")}
              title="Copiar"
            >
              <Copy size={13} />
            </button>
            <button className="btn sm danger" onClick={rotate}>
              Gerar novo
            </button>
          </div>
        </Field>
      </div>

      <div className="card">
        <h2>Regras</h2>
        <Check
          label="Aceitar sincronização do NetQuasar"
          checked={f.enabled}
          onChange={(v) => setF({ ...f, enabled: v })}
        />
        <Check
          label="Na sincronização completa, desativar equipamentos que não vierem na lista"
          checked={f.disable_missing_on_sync}
          onChange={(v) => setF({ ...f, disable_missing_on_sync: v })}
        />
        <div className="form-grid">
          <Field
            label="URL do NetQuasar"
            hint="Para o Quasar Logs também puxar a lista (garantia caso algum envio se perca). Ex.: https://noc.seuprovedor.com.br"
          >
            <input
              value={f.netquasar_url}
              onChange={(e) => setF({ ...f, netquasar_url: e.target.value })}
              placeholder="https://noc.seuprovedor.com.br"
            />
          </Field>
          <Field
            label="Puxar a lista do NetQuasar"
            hint="Usa o mesmo segredo do webhook; respeita as categorias marcadas lá."
          >
            <select
              value={f.pull_hours ?? 24}
              onChange={(e) =>
                setF({ ...f, pull_hours: Number(e.target.value) })
              }
            >
              <option value={0}>Só pelo botão</option>
              <option value={1}>A cada 1 hora</option>
              <option value={6}>A cada 6 horas</option>
              <option value={12}>A cada 12 horas</option>
              <option value={24}>1× por dia</option>
            </select>
          </Field>
          <Field
            label="Chave de API do NetQuasar (opcional)"
            hint="Só se preferir puxar pela chave (NETQUASAR_API_KEYS) em vez do segredo do webhook. Vazio = usa o segredo."
          >
            <input
              value={f.api_key ?? ""}
              onChange={(e) => setF({ ...f, api_key: e.target.value })}
              placeholder="vazio = assinatura com o segredo"
              autoComplete="off"
            />
          </Field>
          <Field
            label="Aceitar só destas origens"
            hint="Um IP ou rede por linha. Vazio = qualquer origem (a assinatura continua obrigatória)."
          >
            <textarea
              rows={3}
              value={ips}
              onChange={(e) => setIps(e.target.value)}
              placeholder={"10.0.0.10\n192.168.0.0/24"}
            />
          </Field>
        </div>
        <div className="row">
          <SaveButton
            busy={busy}
            onClick={() =>
              save({
                ...f,
                allowed_ips: ips
                  .split(/[\n,]/)
                  .map((x) => x.trim())
                  .filter(Boolean),
              })
            }
          />
          <button
            className="btn"
            onClick={pullNow}
            disabled={pulling || !s.settings.netquasar.netquasar_url}
            title={
              s.settings.netquasar.netquasar_url
                ? "Busca agora a lista completa no NetQuasar"
                : "Salve a URL do NetQuasar primeiro"
            }
          >
            <RefreshCw size={13} className={pulling ? "spin" : ""} /> Importar
            do NetQuasar agora
          </button>
        </div>
      </div>

      <div className="card">
        <div className="row between">
          <h2>Últimos recebimentos</h2>
          <button className="btn sm" onClick={() => runRefresh(deliveries.refresh, "Recebimentos atualizados")} title="Atualizar">
            <RefreshCw size={13} />
          </button>
        </div>
        {!deliveries.data ? (
          <Loading />
        ) : deliveries.data.length === 0 ? (
          <div className="empty">Nenhum envio do NetQuasar recebido ainda.</div>
        ) : (
          <>
            <SearchBar
              value={dq}
              onChange={setDq}
              placeholder="Pesquisar evento, IP de origem ou erro..."
              shown={dList.length}
              total={deliveries.data.length}
            >
              <select value={dRes} onChange={(e) => setDRes(e.target.value)}>
                <option value="">Todos os resultados</option>
                <option value="true">Só OK</option>
                <option value="false">Só falhas</option>
              </select>
            </SearchBar>
            {dList.length === 0 ? (
              <NoResults
                onClear={() => {
                  setDq("");
                  setDRes("");
                }}
              />
            ) : (
              <table className="tbl">
                <thead>
                  <tr>
                    <th>Quando</th>
                    <th>Evento</th>
                    <th>Resultado</th>
                    <th className="right">Equip.</th>
                    <th>Origem</th>
                    <th>Detalhe</th>
                  </tr>
                </thead>
                <tbody>
                  {dList.map((d, i) => (
                    <tr key={i}>
                      <td className="nowrap">{fmtDateTime(d.at)}</td>
                      <td className="mono">{d.event || "—"}</td>
                      <td>
                        {d.ok ? (
                          <span className="badge ok">OK</span>
                        ) : (
                          <span className="badge bad">Falhou</span>
                        )}
                      </td>
                      <td className="right">{d.devices}</td>
                      <td className="mono">{d.remote_ip}</td>
                      <td className="hint">{d.error}</td>
                    </tr>
                  ))}
                </tbody>
              </table>
            )}
          </>
        )}
      </div>

      <div className="card">
        <h2>Como o Quasar Logs lê o cadastro do NetQuasar</h2>
        <table className="tbl">
          <tbody>
            <tr>
              <td>Nome</td>
              <td>descrição do equipamento</td>
            </tr>
            <tr>
              <td>IP</td>
              <td>
                IP principal + IPs extras (todos autorizados; logs de qualquer
                um caem no mesmo equipamento)
              </td>
            </tr>
            <tr>
              <td>Ativo</td>
              <td>
                modo operacional «Ativo»; Inativo, Manutenção e Reserva saem da
                whitelist (o histórico fica)
              </td>
            </tr>
            <tr>
              <td>Tipo</td>
              <td>
                OLT → OLT · Mikrotik → MikroTik · Concentrador → Roteador ·
                Switch → Switch · Servidor/Máquina Virtual → Servidor ·
                categoria Appliance/Firewall/CGNAT ou marca Hillstone, Fortinet,
                pfSense, Sophos… → Appliance · resto → Outro
              </td>
            </tr>
            <tr>
              <td>Fabricante</td>
              <td>marca + modelo</td>
            </tr>
            <tr>
              <td>Descrição</td>
              <td>POP · localidade</td>
            </tr>
            <tr>
              <td>Excluído</td>
              <td>
                desativado (não apagado, para os logs antigos manterem o nome)
              </td>
            </tr>
            <tr>
              <td>Sem IP</td>
              <td>ignorado (ex.: gerador)</td>
            </tr>
          </tbody>
        </table>
        <p className="hint">
          Também aceita o formato próprio do Quasar Logs (
          <span className="mono">X-QL-Signature</span>, eventos
          device.upsert/device.delete/devices.sync). Detalhes em
          docs/WEBHOOK-NETQUASAR.md.
        </p>
      </div>
      {dialog}
    </>
  );
}

// ---------------- Rede ----------------

interface NetState {
  interfaces: { name: string; mac: string; up: boolean; addresses: string[] }[];
  gateway: string;
  gateway_iface: string;
  dns: string[];
  hostname: string;
  managed_by_quasar: boolean;
  modes: Record<string, string>;
  pending?: { new_address: string; confirm_url: string; expires_at: string };
  can_apply: boolean;
}

// fillIface preenche o formulário com a situação atual da interface escolhida.
function fillIface(data: NetState, name: string) {
  const iface = data.interfaces.find((i) => i.name === name);
  return {
    iface: name,
    mode: data.modes[name] === "dhcp" ? "dhcp" : "static",
    address: iface?.addresses.find((a) => !a.includes(":")) ?? "",
    gateway: name === data.gateway_iface ? data.gateway : "",
    dns: data.dns.join(", "),
  };
}

function NetworkTab() {
  const toast = useToast();
  const { ask, dialog } = useConfirm();
  const { data, error, reload } = useLoad(() => api.get<NetState>("/network"));
  const [f, setF] = useState({
    iface: "",
    mode: "static",
    address: "",
    gateway: "",
    dns: "",
  });
  const [busy, setBusy] = useState(false);
  const [pending, setPending] = useState<{
    token: string;
    url: string;
    expires: number;
    ip: string;
  } | null>(null);
  const [now, setNow] = useState(Date.now());

  useEffect(() => {
    if (!data || f.iface) return;
    const iface =
      data.interfaces.find((i) => i.name === data.gateway_iface) ??
      data.interfaces[0];
    if (iface) setF(fillIface(data, iface.name));
  }, [data, f.iface]);

  // troca pendente feita antes de recarregar a página: o servidor ainda lembra; mostra a contagem de novo
  useEffect(() => {
    if (!data?.pending || pending) return;
    const tok =
      new URL(
        data.pending.confirm_url || "http://x/",
        window.location.href,
      ).searchParams.get("token") ?? "";
    setPending({
      token: tok,
      url: data.pending.confirm_url,
      expires: new Date(data.pending.expires_at).getTime(),
      ip: data.pending.new_address,
    });
  }, [data, pending]);

  useEffect(() => {
    if (!pending) return;
    const t = setInterval(() => setNow(Date.now()), 1000);
    return () => clearInterval(t);
  }, [pending]);

  const apply = async () => {
    const msg = (
      <>
        <p>
          A rede será alterada para{" "}
          <b>
            {f.mode === "dhcp" ? "DHCP" : `${f.address} (gateway ${f.gateway})`}
          </b>
          .
        </p>
        <p>
          Você terá <b>2 minutos</b> para abrir o endereço novo e confirmar. Sem
          confirmação, a rede anterior volta sozinha.
        </p>
        <p className="hint">
          O IP passa a ser gerenciado por aqui: o Proxmox não sobrescreve mais a
          rede deste contêiner (mas continua mostrando o IP antigo na tela
          dele).
        </p>
      </>
    );
    if (!(await ask(msg))) return;
    setBusy(true);
    try {
      const r = await api.post<any>("/network/apply", {
        iface: f.iface,
        mode: f.mode,
        address: f.address,
        gateway: f.gateway,
        dns: f.dns.split(/[\s,]+/).filter(Boolean),
      });
      setPending({
        token: r.token,
        url: r.pending.confirm_url,
        expires: new Date(r.pending.expires_at).getTime(),
        ip: r.pending.new_address,
      });
    } catch (e: any) {
      toast("err", e.message);
    } finally {
      setBusy(false);
    }
  };

  const confirmHere = async () => {
    try {
      await api.post("/network/confirm", { token: pending?.token });
      toast("ok", "Rede confirmada");
      setPending(null);
      reload();
    } catch (e: any) {
      toast("err", e.message);
    }
  };

  if (!data) return error ? <Alert kind="bad">{error}</Alert> : <Loading />;
  const left = pending
    ? Math.max(0, Math.round((pending.expires - now) / 1000))
    : 0;

  return (
    <>
      {pending && (
        <Alert kind={left > 0 ? "warn" : "bad"}>
          {left > 0 ? (
            <>
              <b>Confirme a rede nova em {left} s.</b>{" "}
              {pending.url ? (
                <>
                  Abra{" "}
                  <a href={pending.url} target="_blank" rel="noreferrer">
                    {pending.url.split("/confirmar-rede")[0]}
                  </a>{" "}
                  e clique em confirmar.
                </>
              ) : (
                "Descubra o IP recebido por DHCP e abra /confirmar-rede?token=" +
                pending.token
              )}{" "}
              Se esta página ainda responde (o IP não mudou), pode confirmar
              aqui:{" "}
              <button className="btn sm" onClick={confirmHere}>
                Confirmar
              </button>
            </>
          ) : (
            "O prazo acabou: se não houve confirmação, a rede anterior foi restaurada."
          )}
        </Alert>
      )}
      {!data.can_apply && (
        <Alert kind="warn">
          Este ambiente não tem o helper do sistema instalado: a rede só pode
          ser consultada.
        </Alert>
      )}
      <div className="grid two">
        <div className="card">
          <h2>Alterar a rede</h2>
          <div className="form-grid">
            <Field label="Interface">
              <select
                value={f.iface}
                onChange={(e) => setF(fillIface(data, e.target.value))}
              >
                {data.interfaces.map((i) => (
                  <option key={i.name}>{i.name}</option>
                ))}
              </select>
            </Field>
            <Field label="Modo">
              <select
                value={f.mode}
                onChange={(e) => setF({ ...f, mode: e.target.value })}
              >
                <option value="static">IP fixo</option>
                <option value="dhcp">DHCP</option>
              </select>
            </Field>
            {f.mode === "static" && (
              <>
                <Field
                  label="Endereço IPv4 / máscara"
                  hint="Formato CIDR, ex.: 10.0.0.50/24"
                >
                  <input
                    value={f.address}
                    onChange={(e) => setF({ ...f, address: e.target.value })}
                  />
                </Field>
                <Field label="Gateway">
                  <input
                    value={f.gateway}
                    onChange={(e) => setF({ ...f, gateway: e.target.value })}
                  />
                </Field>
              </>
            )}
            <Field
              label="DNS"
              hint="Separados por vírgula (até 3). Vazio = não mexe no DNS."
            >
              <input
                value={f.dns}
                onChange={(e) => setF({ ...f, dns: e.target.value })}
                placeholder="1.1.1.1, 8.8.8.8"
              />
            </Field>
          </div>
          <button
            className="btn primary"
            onClick={apply}
            disabled={busy || !data.can_apply || !!(pending && left > 0)}
          >
            {busy ? <Spinner size={14} /> : <Globe size={14} />} Aplicar com
            confirmação
          </button>
        </div>
        <div className="card">
          <h2>Situação atual</h2>
          <p>
            Hostname: <b>{data.hostname}</b>
          </p>
          {data.interfaces.map((i) => (
            <p key={i.name}>
              <span className={`dot ${i.up ? "ok" : "bad"}`} /> <b>{i.name}</b>{" "}
              <span className="hint">{data.modes[i.name] ?? ""}</span>
              <br />
              <span className="mono">{i.addresses.join(", ") || "sem IP"}</span>
            </p>
          ))}
          <p>
            Gateway: <span className="mono">{data.gateway || "—"}</span>
            <br />
            DNS: <span className="mono">{data.dns.join(", ") || "—"}</span>
          </p>
          {data.managed_by_quasar ? (
            <span className="badge info">Rede gerenciada pelo Quasar Logs</span>
          ) : (
            <span className="badge muted">Rede gerenciada pelo Proxmox</span>
          )}
        </div>
      </div>
      <PortCard />
      {dialog}
    </>
  );
}

interface PortState {
  port: number;
  can_apply: boolean;
  pending?: { old_port: number; new_port: number; expires_at: string };
}

// Porta da interface web: troca com confirmação pelo endereço novo e volta sozinha em 2 minutos.
function PortCard() {
  const toast = useToast();
  const { ask, dialog } = useConfirm();
  const { data, error, reload } = useLoad(() => api.get<PortState>("/port"));
  const [port, setPort] = useState("");
  const [busy, setBusy] = useState(false);
  const [go, setGo] = useState<{
    url: string;
    at: number;
    expires: number;
  } | null>(null);
  const [now, setNow] = useState(Date.now());

  const urlFor = (p: number, path = "/") =>
    `${window.location.protocol}//${window.location.hostname}:${p}${path}`;

  const filled = useRef(false);
  useEffect(() => {
    if (data && !filled.current) {
      filled.current = true;
      setPort(String(data.port));
    }
  }, [data]);

  const pend = data?.pending;
  const ticking = !!go || !!pend;
  useEffect(() => {
    if (!ticking) return;
    const t = setInterval(() => setNow(Date.now()), 500);
    return () => clearInterval(t);
  }, [ticking]);

  // depois de aplicar, leva o navegador para a página de confirmação na porta nova
  useEffect(() => {
    if (go && now >= go.at) window.location.href = go.url;
  }, [go, now]);

  const apply = async () => {
    const n = Number(port);
    if (!Number.isInteger(n) || n < 1 || n > 65535)
      return toast("err", "Porta inválida: use um número de 1 a 65535");
    const msg = (
      <>
        <p>
          A interface web vai sair da porta <b>{data?.port}</b> e passar para a
          porta <b>{n}</b>. O serviço reinicia (a coleta de logs continua pelo
          rsyslog e nada se perde).
        </p>
        <p>
          Em seguida este navegador abre{" "}
          <span className="mono">{urlFor(n)}</span> e confirma sozinho. Se esse
          endereço não abrir (firewall, proxy), a porta <b>{data?.port}</b>{" "}
          volta sozinha em <b>2 minutos</b>.
        </p>
        <p className="hint">
          Libere a porta nova no firewall antes. Se você acessa por um proxy
          reverso (HTTPS), ajuste o proxy também.
        </p>
      </>
    );
    if (!(await ask(msg))) return;
    setBusy(true);
    try {
      const r = await api.post<any>("/port/apply", { port: n });
      setGo({
        url: urlFor(r.new_port, `/confirmar-porta?token=${r.token}`),
        at: Date.now() + 5000,
        expires: new Date(r.expires_at).getTime(),
      });
    } catch (e: any) {
      toast("err", e.message);
      reload();
    } finally {
      setBusy(false);
    }
  };

  if (!data) return error ? <Alert kind="bad">{error}</Alert> : null;
  const goLeft = go ? Math.max(0, Math.ceil((go.at - now) / 1000)) : 0;
  const pendLeft = pend
    ? Math.max(
        0,
        Math.round((new Date(pend.expires_at).getTime() - now) / 1000),
      )
    : 0;

  return (
    <div className="card mt">
      <h2>Porta da interface web</h2>
      {go ? (
        <Alert kind="warn">
          <b>Porta trocada.</b> Abrindo{" "}
          <a href={go.url}>{go.url.split("/confirmar-porta")[0]}</a> em {goLeft}{" "}
          s para confirmar… Se a página não abrir, volte a{" "}
          <span className="mono">{urlFor(data.port)}</span> depois de 2 minutos:
          a porta anterior terá voltado.
        </Alert>
      ) : pend && pendLeft > 0 ? (
        <Alert kind="warn">
          Troca da porta {pend.old_port} para {pend.new_port} aguardando
          confirmação ({pendLeft} s). Abra{" "}
          <a href={urlFor(pend.new_port)}>{urlFor(pend.new_port)}</a>; sem
          confirmação, a porta {pend.old_port} volta sozinha.
        </Alert>
      ) : null}
      {!data.can_apply && (
        <Alert kind="warn">
          Este ambiente não tem o helper do sistema instalado: a porta só pode
          ser consultada.
        </Alert>
      )}
      <p>
        A interface responde em{" "}
        <span className="mono">{urlFor(data.port)}</span>.
      </p>
      <div className="form-grid">
        <Field
          label="Nova porta"
          hint="De 1 a 65535. Não use 514 (syslog), 10514 nem 5432 (usadas pelo sistema)."
        >
          <input
            type="number"
            min={1}
            max={65535}
            value={port}
            onChange={(e) => setPort(e.target.value)}
          />
        </Field>
      </div>
      <button
        className="btn primary"
        onClick={apply}
        disabled={
          busy ||
          !data.can_apply ||
          !!go ||
          (!!pend && pendLeft > 0) ||
          port === String(data.port) ||
          !port
        }
      >
        {busy ? <Spinner size={14} /> : <Server size={14} />} Trocar porta com
        confirmação
      </button>
      {dialog}
    </div>
  );
}

// ---------------- Sistema ----------------

interface Release {
  tag: string;
  name: string;
  version: string;
  commit: string;
  published_at: string;
  notes: string;
  size: number;
  page: string;
}
interface UpdateState {
  repo: string;
  current: { version: string; commit: string; build_date: string };
  checked_at?: string;
  error?: string;
  latest?: Release;
  available: Release[];
  up_to_date: boolean;
  known: boolean;
  run?: {
    running: boolean;
    started_at?: string;
    finished: boolean;
    exit_code?: number;
    target?: string;
    output: string;
  };
}

const relLabel = (r: Release) =>
  `${r.version}${r.commit ? ` (${r.commit})` : ` (${r.tag})`}`;

// Atualizações: procura versões novas nas Releases do GitHub e roda o atualizar.sh pelo helper.
type Watch = { target: string; from: string; at: number };
const WATCH_KEY = "ql_update_watch";

function UpdateCard() {
  const toast = useToast();
  const { ask, dialog } = useConfirm();
  const [st, setSt] = useState<UpdateState | null>(null);
  const [err, setErr] = useState("");
  const [busy, setBusy] = useState<"" | "check" | "apply">("");
  const [offline, setOffline] = useState(false); // serviço reiniciando durante a atualização
  const [showLog, setShowLog] = useState(false);
  const logRef = useRef<HTMLPreElement>(null);
  const runRefresh = useRefresh();
  // atualização sendo acompanhada por esta tela: sobrevive ao serviço reiniciar e a recarregar a página, e só
  // termina quando o resultado aparece (ou a versão instalada muda), para nunca sumir sem dizer como acabou
  const [watch, setWatch] = useState<Watch | null>(() => {
    try {
      return JSON.parse(sessionStorage.getItem(WATCH_KEY) || "null");
    } catch {
      return null;
    }
  });
  const watchRef = useRef(watch);
  const setWatching = (w: Watch | null) => {
    watchRef.current = w;
    setWatch(w);
    if (w) sessionStorage.setItem(WATCH_KEY, JSON.stringify(w));
    else sessionStorage.removeItem(WATCH_KEY);
  };

  const load = async () => {
    let s: UpdateState;
    try {
      s = await api.get<UpdateState>("/system/update");
    } catch (e: any) {
      if (watchRef.current) setOffline(true); // reiniciando no meio da atualização: tenta de novo em 2 s
      else setErr(e.message);
      return;
    }
    setSt(s);
    setOffline(false);
    setErr("");
    const w = watchRef.current;
    const run = s.run;
    if (!w) {
      if (run?.running) setWatching({ target: run.target || "", from: s.current.commit || s.current.version, at: Date.now() });
      return;
    }
    if (run?.running) return;
    const now = s.current.commit || s.current.version;
    if (run?.finished) {
      setWatching(null);
      setShowLog(true);
      if (run.exit_code === 0) toast("ok", `Atualização concluída: Quasar Logs ${s.current.version}${s.current.commit ? ` (${s.current.commit})` : ""}`);
      else toast("err", "A atualização não foi concluída e a versão anterior foi mantida. Veja o registro.");
    } else if (now !== w.from) {
      setWatching(null);
      toast("ok", `Atualização concluída: Quasar Logs ${s.current.version}${s.current.commit ? ` (${s.current.commit})` : ""}`);
    } else if (!run) {
      // o servidor diz que nada está rodando e não há resultado gravado: acabou sem trocar a versão
      setWatching(null);
      toast("err", `A atualização terminou sem trocar a versão (continua ${s.current.version}). Confira o registro em /var/log/quasarlogs.`);
    } else if (Date.now() - w.at > 30 * 60_000) {
      setWatching(null);
      toast("err", "A atualização não informou o resultado em 30 minutos. Confira em Sistema e no registro.");
    }
  };
  useEffect(() => {
    load();
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);

  const running = !!st?.run?.running || !!watch;
  // acompanha a atualização a cada 2 s (inclusive enquanto o serviço reinicia)
  useEffect(() => {
    if (!running) return;
    const t = setInterval(load, 2000);
    return () => clearInterval(t);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [running]);
  useEffect(() => {
    if (logRef.current) logRef.current.scrollTop = logRef.current.scrollHeight;
  }, [st?.run?.output, showLog]);

  const check = () =>
    runRefresh(
      async () => {
        const s = await api.post<UpdateState>("/system/update/check");
        setSt(s);
        if (s.error) throw new Error(s.error);
        return s;
      },
      (s) =>
        s.up_to_date
          ? "Você já está na versão mais nova"
          : s.available.length > 0
            ? `${s.available.length} versão(ões) nova(s) disponível(is)`
            : "Lista de versões atualizada",
    );

  const apply = async (r: Release) => {
    const msg = (
      <>
        <p>
          Atualizar o Quasar Logs de <b>{st?.current.version}</b> para{" "}
          <b>{relLabel(r)}</b>?
        </p>
        <p>
          Antes de trocar, é feita cópia das configurações do banco e dos
          arquivos do programa. Depois, tudo é verificado de novo; se o serviço
          não subir ou a coleta parar, ele{" "}
          <b>volta sozinho para a versão atual</b>.
        </p>
        <p className="hint">
          A interface fica fora do ar por alguns segundos enquanto o serviço
          reinicia. Os logs continuam chegando (o rsyslog guarda e entrega
          depois).
        </p>
      </>
    );
    if (!(await ask(msg))) return;
    setBusy("apply");
    try {
      const s = await api.post<UpdateState>("/system/update/apply", { tag: r.tag });
      setWatching({ target: relLabel(r), from: s.current.commit || s.current.version, at: Date.now() });
      setSt(s);
      setShowLog(true);
      toast("info", `Atualização para ${relLabel(r)} iniciada. Acompanhe o registro abaixo.`);
    } catch (e: any) {
      toast("err", e.message);
    } finally {
      setBusy("");
    }
  };

  if (!st) return err ? <Alert kind="bad">{err}</Alert> : null;
  const run = st.run;
  const cur = st.current;
  const candidates = st.known ? st.available : st.latest ? [st.latest] : [];
  const ok = run?.finished && run.exit_code === 0;
  const changed =
    ok && !!run?.target && !run.target.includes(cur.commit || "\u0000"); // a página ainda é da versão antiga

  return (
    <div className="card mb">
      <div className="card-head">
        <h2>Atualizações</h2>
        <button className="btn sm" onClick={check} disabled={!!busy || running}>
          <RefreshCw size={13} />{" "}
          Verificar agora
        </button>
      </div>
      <p>
        Versão instalada: <b>{cur.version}</b>
        {cur.commit && <span className="mono"> ({cur.commit})</span>}
        {cur.build_date && (
          <span className="hint">
            {" "}
            · gerada em {fmtDateTime(cur.build_date)}
          </span>
        )}{" "}
        {!running && st.up_to_date && <span className="badge ok">Em dia</span>}
        {!running && st.known && st.available.length > 0 && (
          <span className="badge info">
            {st.available.length} versão(ões) nova(s)
          </span>
        )}
      </p>
      {st.error && <Alert kind="warn">{st.error}</Alert>}

      {running && (
        <Alert kind="warn">
          <Spinner size={13} /> <b>{run?.target || watch?.target ? `Atualizando para ${run?.target || watch?.target}…` : "Atualização em andamento…"}</b>{" "}
          {offline
            ? "O serviço está reiniciando; esta tela volta sozinha em instantes."
            : "Acompanhe abaixo. Não precisa ficar nesta tela."}
        </Alert>
      )}
      {!running && run?.finished && (
        <Alert kind={ok ? "ok" : "bad"}>
          {ok ? (
            <>
              <b>Atualização para {run.target} concluída.</b>{" "}
              {changed && (
                <button
                  className="btn sm"
                  onClick={() => window.location.reload()}
                >
                  Recarregar a página
                </button>
              )}
            </>
          ) : (
            <>
              <b>A atualização para {run.target} não foi concluída</b> (código{" "}
              {run.exit_code}). Se a troca chegou a acontecer, a versão anterior
              foi restaurada. Veja o registro abaixo.
            </>
          )}
        </Alert>
      )}

      {!running && candidates.length > 0 && (
        <div className="releases">
          {!st.known && (
            <p className="hint">
              Não deu para identificar a versão instalada; esta é a mais nova
              publicada:
            </p>
          )}
          {candidates.slice(0, 5).map((r, i) => (
            <div key={r.tag} className="release">
              <div>
                <b>{relLabel(r)}</b>{" "}
                {i === 0 && <span className="badge ok">mais nova</span>}
                <span className="hint">
                  {" "}
                  · publicada em {fmtDateTime(r.published_at)}
                </span>
                {r.notes && (
                  <div className="release-notes">{r.notes.split("\n")[0]}</div>
                )}
              </div>
              <button
                className={`btn sm ${i === 0 ? "primary" : ""}`}
                onClick={() => apply(r)}
                disabled={!!busy}
              >
                {busy === "apply" ? (
                  <Spinner size={13} />
                ) : (
                  <Download size={13} />
                )}{" "}
                Atualizar
              </button>
            </div>
          ))}
          {candidates.length > 5 && (
            <p className="hint">
              e mais {candidates.length - 5} versão(ões) anteriores.
            </p>
          )}
        </div>
      )}

      {(run || running) && (
        <>
          <button className="linkbtn" onClick={() => setShowLog(!showLog)}>
            {showLog || running ? "Esconder" : "Ver"} registro da{" "}
            {running ? "atualização" : "última atualização"}
          </button>
          {(showLog || running) && (
            <pre ref={logRef} className="update-log">
              {run?.output || (offline ? "O serviço está reiniciando…" : "Iniciando…")}
            </pre>
          )}
        </>
      )}
      <p className="hint mt">
        {st.checked_at
          ? `Última verificação: ${fmtDateTime(st.checked_at)}. `
          : ""}
        Procura automaticamente a cada 12 horas em github.com/{st.repo}. Pela
        linha de comando:{" "}
        <span className="mono">bash /opt/quasarlogs/atualizar.sh</span>
      </p>
      {dialog}
    </div>
  );
}

// Licença da Central NQ (check-in a cada 5 min; ver internal/license).
function LicenseCard() {
  const { data, reload } = useLoad(() =>
    api.get<LicenseStatus>("/license/status"),
  );
  const runRefresh = useRefresh();
  const check = () =>
    runRefresh(async () => {
      const s = await api.post<LicenseStatus>("/license/refresh");
      reload();
      if (!s.allowed) throw new Error(s.reason || "licença bloqueada");
      return s;
    }, "Licença confirmada na Central NQ");
  if (!data) return null;
  return (
    <div className="card">
      <div className="row between">
        <h2>Licença (Central NQ)</h2>
        {data.enabled && (
          <button className="btn sm" onClick={check}>
            <RefreshCw size={13} /> Verificar
            agora
          </button>
        )}
      </div>
      {!data.enabled ? (
        <div className="hint">
          Licença desligada (versão de desenvolvimento, sem chave de licença).
        </div>
      ) : (
        <table className="tbl">
          <tbody>
            <tr>
              <td>Situação</td>
              <td>
                {data.allowed ? (
                  <span className="badge ok">liberada</span>
                ) : (
                  <span className="badge bad">bloqueada</span>
                )}
              </td>
            </tr>
            {data.customer_name && (
              <tr>
                <td>Cliente</td>
                <td>
                  {data.customer_name}
                  {data.plan_name ? ` · plano ${data.plan_name}` : ""}
                  {data.instance_name
                    ? ` · servidor ${data.instance_name}`
                    : ""}
                </td>
              </tr>
            )}
            <tr>
              <td>Central</td>
              <td className="mono">
                {data.central_url}{" "}
                <span className="hint">chave {data.key_id}</span>
              </td>
            </tr>
            <tr>
              <td>Último contato</td>
              <td>
                {data.last_ok_at ? fmtDateTime(data.last_ok_at) : "—"}
                {data.last_error && (
                  <div className="hint">
                    última tentativa falhou: {data.last_error}
                  </div>
                )}
              </td>
            </tr>
            <tr>
              <td>Vale sem contato até</td>
              <td>{data.valid_until ? fmtDateTime(data.valid_until) : "—"}</td>
            </tr>
          </tbody>
        </table>
      )}
      {data.notice && <Alert kind="warn">{data.notice}</Alert>}
      {data.enabled && !data.allowed && data.reason && (
        <Alert kind="bad">{data.reason}</Alert>
      )}
    </div>
  );
}

function SystemTab() {
  const toast = useToast();
  const { data, reload, refresh } = useLoad(() => api.get<any>("/system"));
  const runRefresh = useRefresh();
  const [aq, setAq] = useState("");
  const [aqDeb, setAqDeb] = useState("");
  const [ag, setAg] = useState("");
  useEffect(() => {
    const t = setTimeout(() => setAqDeb(aq), 350); // espera parar de digitar
    return () => clearTimeout(t);
  }, [aq]);
  const audit = useLoad(
    () =>
      api.get<any[]>(
        `/system/audit?${new URLSearchParams({ q: aqDeb, grupo: ag })}`,
      ),
    [aqDeb, ag],
  );

  const restart = async () => {
    try {
      await api.post("/system/rsyslog/restart");
      toast("ok", "rsyslog reiniciado");
      reload();
    } catch (e: any) {
      toast("err", e.message);
    }
  };

  if (!data) return <Loading />;
  const ing: IngestStats = data.ingest;
  const svc = (st: string) => (
    <span
      className={`badge ${st === "active" ? "ok" : st === "indisponível" ? "muted" : "bad"}`}
    >
      {st === "active" ? "ativo" : st}
    </span>
  );
  return (
    <>
      <LicenseCard />
      <UpdateCard />
      <div className="grid two">
        <div className="card">
          <div className="row between">
            <h2>Serviços</h2>
            <button className="btn sm" onClick={() => runRefresh(refresh, "Situação dos serviços atualizada")} title="Atualizar">
              <RefreshCw size={13} />
            </button>
          </div>
          <table className="tbl">
            <tbody>
              <tr>
                <td>Quasar Logs</td>
                <td>{svc(data.services.quasarlogs)}</td>
                <td className="hint">
                  v{data.version} {data.commit && `(${data.commit})`}
                </td>
              </tr>
              <tr>
                <td>rsyslog</td>
                <td>{svc(data.services.rsyslog)}</td>
                <td className="right">
                  <button
                    className="btn sm"
                    onClick={restart}
                    disabled={!data.helper_available}
                  >
                    Reiniciar
                  </button>
                </td>
              </tr>
              <tr>
                <td>PostgreSQL</td>
                <td>
                  <span className="badge ok">conectado</span>
                </td>
                <td className="hint">{data.postgres}</td>
              </tr>
            </tbody>
          </table>
          {!data.rsyslog_in_sync && data.helper_available && (
            <Alert kind="warn">
              O arquivo {data.rsyslog_conf} está diferente das configurações.
            </Alert>
          )}
          <p className="hint mt">
            {data.hostname} · {data.os} · {data.go} · no ar desde{" "}
            {fmtDateTime(data.started_at)}
          </p>
        </div>
        <div className="card">
          <h2>Ingestão (desde que o serviço subiu)</h2>
          <table className="tbl">
            <tbody>
              <tr>
                <td>Recebidos do rsyslog</td>
                <td className="right">{fmtNumber(ing.received)}</td>
              </tr>
              <tr>
                <td>Gravados</td>
                <td className="right">{fmtNumber(ing.stored)}</td>
              </tr>
              <tr>
                <td>Descartados (fora da whitelist)</td>
                <td className="right">{fmtNumber(ing.dropped_unknown)}</td>
              </tr>
              <tr>
                <td>Mensagens inválidas</td>
                <td className="right">{fmtNumber(ing.parse_errors)}</td>
              </tr>
              <tr>
                <td>Fila interna / conexões</td>
                <td className="right">
                  {fmtNumber(ing.queue_len)} / {ing.connections}
                </td>
              </tr>
              <tr>
                <td>Taxa atual</td>
                <td className="right">{ing.rate_per_sec.toFixed(1)} msg/s</td>
              </tr>
            </tbody>
          </table>
          {ing.last_flush_error && (
            <Alert kind="bad">{ing.last_flush_error}</Alert>
          )}
        </div>
      </div>
      <div className="card">
        <h2>Auditoria</h2>
        <SearchBar
          value={aq}
          onChange={setAq}
          placeholder="Pesquisar usuário, ação, IP ou detalhe..."
          shown={audit.data?.length ?? 0}
          total={audit.data?.length ?? 0}
        >
          <select value={ag} onChange={(e) => setAg(e.target.value)}>
            <option value="">Todas as ações</option>
            <option value="login">Logins (inclusive falhas)</option>
            <option value="login.falhou">Só logins que falharam</option>
            <option value="usuario">Usuários</option>
            <option value="equipamento">Equipamentos</option>
            <option value="config">Configurações</option>
            <option value="integracao">Integração NetQuasar</option>
            <option value="rede">Rede</option>
            <option value="rsyslog">rsyslog</option>
            <option value="manutencao">Manutenção</option>
            <option value="nat">Consultas de NAT (Marco Civil)</option>
            <option value="logs">Exportações de logs</option>
            <option value="porta">Porta da interface</option>
            <option value="sistema">Sistema e atualizações</option>
            <option value="setup">Primeiro acesso</option>
          </select>
        </SearchBar>
        <p className="hint" style={{ marginTop: -4 }}>
          Mostra os 300 eventos mais recentes que atendem à pesquisa (a
          auditoria guarda 1 ano).
        </p>
        {audit.error && <Alert kind="bad">{audit.error}</Alert>}
        {!audit.data ? (
          <Loading />
        ) : audit.data.length === 0 ? (
          <NoResults
            onClear={() => {
              setAq("");
              setAg("");
            }}
          />
        ) : (
          <div
            className="table-wrap"
            style={{ maxHeight: 420, overflow: "auto" }}
          >
            <table className="tbl">
              <thead>
                <tr>
                  <th>Quando</th>
                  <th>Usuário</th>
                  <th>Ação</th>
                  <th>Detalhe</th>
                  <th>IP</th>
                </tr>
              </thead>
              <tbody>
                {audit.data.map((a) => (
                  <tr key={a.id}>
                    <td className="nowrap">{fmtDateTime(a.at)}</td>
                    <td>{a.username || "—"}</td>
                    <td className="mono">{a.action}</td>
                    <td
                      className="mono hint"
                      style={{
                        maxWidth: 420,
                        overflow: "hidden",
                        textOverflow: "ellipsis",
                        whiteSpace: "nowrap",
                      }}
                      title={a.detail ? JSON.stringify(a.detail) : ""}
                    >
                      <Highlight
                        text={
                          a.detail && Object.keys(a.detail).length
                            ? JSON.stringify(a.detail)
                            : ""
                        }
                        terms={aqDeb
                          .split(/\s+/)
                          .filter((x) => !x.startsWith("-"))}
                      />
                    </td>
                    <td className="mono">{a.ip}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        )}
      </div>
    </>
  );
}
