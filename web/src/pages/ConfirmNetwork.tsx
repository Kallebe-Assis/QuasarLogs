import { useState } from "react";
import { api } from "../api";
import { Alert, Spinner } from "../components/ui";

// Aberta pelo endereço novo depois de trocar o IP: confirma e cancela o desfazer automático.
export default function ConfirmNetwork() {
  const token = new URLSearchParams(window.location.search).get("token") || "";
  const [state, setState] = useState<"idle" | "busy" | "ok" | "err">("idle");
  const [msg, setMsg] = useState("");

  const confirm = async () => {
    setState("busy");
    try {
      await api.post("/network/confirm", { token });
      setState("ok");
    } catch (e: any) {
      setMsg(e.message);
      setState("err");
    }
  };

  return (
    <div className="auth">
      <div className="box">
        <div className="logo">
          <img src="/favicon.svg" alt="" />
          <b>Confirmar a nova rede</b>
          <small>Endereço atual: {window.location.host}</small>
        </div>
        <div className="card">
          {state === "ok" ? (
            <>
              <Alert kind="ok">Rede confirmada. A configuração nova fica valendo.</Alert>
              <a className="btn primary" href="/">
                Ir para o login
              </a>
            </>
          ) : (
            <>
              <p>
                Se você está vendo esta página, o Quasar Logs já responde no endereço novo. Confirme para manter a
                configuração; sem a confirmação, a rede anterior volta sozinha em 2 minutos.
              </p>
              {state === "err" && <Alert kind="bad">{msg}</Alert>}
              <button className="btn primary" onClick={confirm} disabled={!token || state === "busy"}>
                {state === "busy" && <Spinner />} Confirmar nova rede
              </button>
              {!token && <p className="hint mt">Link sem código de confirmação.</p>}
            </>
          )}
        </div>
      </div>
    </div>
  );
}
