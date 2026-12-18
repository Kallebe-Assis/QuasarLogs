import { useRef, useState } from "react";
import { CloudUpload, Download, Upload } from "lucide-react";
import { api, fmtDateTime } from "../api";
import { Alert, Check, Spinner, useConfirm, useLoad, useToast } from "../components/ui";

type BackupState = { last_try_at?: string; last_ok_at?: string; last_error?: string };
type Status = { central: boolean; state?: BackupState };
type ImportResult = {
  result: { settings: number; devices: number; device_ips: number; users: number; skipped: string[]; syslog_changed: boolean };
  rsyslog_applied?: boolean;
  rsyslog_error?: string;
};

/** Configurações → Backup: cópia das configurações na Central NQ, baixar o arquivo e importar (restaurar). */
export function BackupTab() {
  const toast = useToast();
  const { data, reload } = useLoad(() => api.get<Status>("/settings/config-backup"));
  const { ask, dialog } = useConfirm();
  const [sending, setSending] = useState(false);
  const [importing, setImporting] = useState(false);
  const [users, setUsers] = useState(false);
  const [result, setResult] = useState<ImportResult | null>(null);
  const file = useRef<HTMLInputElement>(null);
  const st = data?.state;

  const send = async () => {
    setSending(true);
    try {
      await api.post("/settings/config-backup/send");
      toast("ok", "Backup enviado para a Central NQ");
    } catch (e: any) {
      toast("err", e.message);
    } finally {
      setSending(false);
      reload();
    }
  };

  const download = () => {
    // download direto (GET com a sessão): o navegador salva o arquivo
    window.location.href = "/api/v1/settings/config-export";
  };

  const pick = async (f: File) => {
    const ok = await ask(
      <>
        <p>
          Importar <b>{f.name}</b>? As configurações do sistema (geral, coleta, retenção, integração NetQuasar e NAT), os equipamentos
          e os IPs extras do arquivo substituem os atuais com o mesmo IP. Nada é apagado.
        </p>
        {users && <p>Os usuários do arquivo também voltam, <b>com a senha que tinham no backup</b>.</p>}
      </>,
      true,
    );
    if (!ok) return;
    setImporting(true);
    setResult(null);
    try {
      const text = await f.text();
      const res = await fetch(`/api/v1/settings/config-import${users ? "?users=1" : ""}`, {
        method: "POST",
        headers: { "X-QL-Request": "1", "Content-Type": "application/json" },
        credentials: "same-origin",
        body: text,
      });
      const j = await res.json().catch(() => null);
      if (!res.ok) throw new Error(j?.error || `erro ${res.status}`);
      setResult(j);
      toast("ok", "Configuração importada");
    } catch (e: any) {
      toast("err", e.message);
    } finally {
      setImporting(false);
      if (file.current) file.current.value = "";
    }
  };

  return (
    <>
      {dialog}
      <div className="card">
        <div className="row between">
          <h2>Cópia na Central NQ</h2>
          <button className="btn sm" onClick={send} disabled={sending || !data?.central}>
            {sending ? <Spinner size={13} /> : <CloudUpload size={13} />} Enviar agora
          </button>
        </div>
        <p className="hint">
          Uma vez por dia (e sempre que a Central pede, no backup agendado dela) o Quasar Logs envia para a Central NQ um arquivo só com as
          configurações: ajustes do sistema, equipamentos liberados com os IPs extras e usuários. Os logs não entram. O arquivo vai cifrado
          com a chave de licença; na Central ele aparece em Servidor → aba Backups.
        </p>
        {!data ? null : !data.central ? (
          <Alert kind="warn">Sem licença da Central NQ configurada: o envio automático está desligado. Baixe o arquivo abaixo para guardar.</Alert>
        ) : (
          <table className="tbl">
            <tbody>
              <tr>
                <td>Último envio aceito</td>
                <td>{st?.last_ok_at ? fmtDateTime(st.last_ok_at) : "nenhum ainda"}</td>
              </tr>
              <tr>
                <td>Última tentativa</td>
                <td>
                  {st?.last_try_at ? fmtDateTime(st.last_try_at) : "—"}
                  {st?.last_error && <div className="hint">falhou: {st.last_error}</div>}
                </td>
              </tr>
            </tbody>
          </table>
        )}
      </div>

      <div className="card">
        <h2>Baixar e importar</h2>
        <p className="hint">
          O arquivo contém o segredo do webhook, a chave da API do NetQuasar e o hash das senhas dos usuários: guarde em local seguro.
          O backup baixado da Central (aba Backups do servidor) é o mesmo arquivo.
        </p>
        <div className="row" style={{ gap: 8, flexWrap: "wrap" }}>
          <button className="btn" onClick={download}>
            <Download size={14} /> Baixar configuração (.json)
          </button>
          <button className="btn primary" onClick={() => file.current?.click()} disabled={importing}>
            {importing ? <Spinner size={13} /> : <Upload size={14} />} Importar configuração…
          </button>
          <input ref={file} type="file" accept=".json,application/json" hidden onChange={(e) => e.target.files?.[0] && pick(e.target.files[0])} />
        </div>
        <div style={{ marginTop: 10 }}>
          <Check label="Restaurar também os usuários (com as senhas do backup)" checked={users} onChange={setUsers} />
        </div>
        {result && (
          <Alert kind={result.result.skipped.length ? "warn" : "ok"}>
            Importado: {result.result.settings} seções de configuração, {result.result.devices} equipamentos, {result.result.device_ips} IPs
            extras{users ? `, ${result.result.users} usuários` : ""}.
            {result.rsyslog_applied && " Coleta (rsyslog) aplicada com as portas do backup."}
            {result.rsyslog_error && ` Não consegui aplicar a coleta (rsyslog): ${result.rsyslog_error}. Use Sistema → Aplicar rsyslog.`}
            {result.result.skipped.length > 0 && (
              <ul style={{ margin: "6px 0 0" }}>
                {result.result.skipped.slice(0, 20).map((s) => (
                  <li key={s}>{s}</li>
                ))}
                {result.result.skipped.length > 20 && <li>… e mais {result.result.skipped.length - 20}</li>}
              </ul>
            )}
          </Alert>
        )}
      </div>
    </>
  );
}
