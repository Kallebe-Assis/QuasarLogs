import { useState } from "react";
import { RefreshCw, ShieldAlert } from "lucide-react";
import { api, fmtDateTime, LicenseStatus } from "../api";
import { Alert, Spinner } from "../components/ui";

// Tela de bloqueio: a licença da Central NQ não está liberada (cliente/servidor bloqueado, chave em outro
// servidor, sem contato há mais de 72 h ou instalação sem chave). A coleta de syslog continua gravando.
export default function LicenseBlocked({ st, onChange }: { st: LicenseStatus; onChange: (s: LicenseStatus) => void }) {
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState("");
  const retry = async () => {
    setBusy(true);
    setErr("");
    try {
      const s = await api.post<LicenseStatus>("/license/refresh");
      onChange(s);
      if (!s.allowed) setErr("A Central NQ continua informando o bloqueio.");
    } catch (e: any) {
      setErr(e.message);
    } finally {
      setBusy(false);
    }
  };
  return (
    <div className="auth">
      <div className="box">
        <div className="card license-blocked">
          <div className="row" style={{ gap: 10 }}>
            <ShieldAlert size={26} className="bad-ico" />
            <h2 style={{ margin: 0 }}>Acesso bloqueado</h2>
          </div>
          <p>{st.reason || "A licença deste Quasar Logs não está liberada na Central NQ."}</p>
          {st.customer_name && (
            <p className="hint">
              Cliente: <b>{st.customer_name}</b>
              {st.instance_name ? <> · servidor {st.instance_name}</> : null}
            </p>
          )}
          <p className="hint">
            Os logs dos equipamentos continuam sendo recebidos e guardados; só o acesso à interface fica travado até a licença ser liberada.
            Entre em contato com o suporte.
          </p>
          {st.last_check_at && <p className="hint">Última verificação: {fmtDateTime(st.last_check_at)}{st.last_error ? ` (${st.last_error})` : ""}</p>}
          {err && <Alert kind="warn">{err}</Alert>}
          <button className="btn primary" onClick={retry} disabled={busy}>
            {busy ? <Spinner /> : <RefreshCw size={14} />} Verificar novamente
          </button>
        </div>
      </div>
    </div>
  );
}
