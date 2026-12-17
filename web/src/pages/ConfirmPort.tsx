import { useEffect, useRef, useState } from "react";
import { api } from "../api";
import { Alert, Spinner } from "../components/ui";

// Aberta pelo endereço com a porta nova depois da troca: confirma sozinha e cancela o desfazer
// automático. Se o serviço ainda estiver reiniciando, tenta de novo por alguns segundos.
export default function ConfirmPort() {
  const token = new URLSearchParams(window.location.search).get("token") || "";
  const [state, setState] = useState<"busy" | "ok" | "err">(token ? "busy" : "err");
  const [msg, setMsg] = useState(token ? "" : "Link sem código de confirmação.");
  const started = useRef(false);

  const confirm = async () => {
    setState("busy");
    for (let i = 0; i < 8; i++) {
      try {
        await api.post("/port/confirm", { token });
        setState("ok");
        return;
      } catch (e: any) {
        setMsg(e.message);
        if (!/ainda não reiniciou/.test(e.message ?? "")) break;
        await new Promise((r) => setTimeout(r, 2000));
      }
    }
    setState("err");
  };

  useEffect(() => {
    if (token && !started.current) {
      started.current = true;
      confirm();
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);

  return (
    <div className="auth">
      <div className="box">
        <div className="logo">
          <img src="/favicon.svg" alt="" />
          <b>Confirmar a nova porta</b>
          <small>Endereço atual: {window.location.host}</small>
        </div>
        <div className="card">
          {state === "ok" && (
            <>
              <Alert kind="ok">Porta confirmada. A partir de agora a interface fica em {window.location.host}.</Alert>
              <a className="btn primary" href="/configuracoes/rede">
                Ir para o Quasar Logs
              </a>
            </>
          )}
          {state === "busy" && (
            <p>
              <Spinner /> Confirmando a nova porta…
            </p>
          )}
          {state === "err" && (
            <>
              <Alert kind="bad">{msg}</Alert>
              <p className="hint">
                Sem confirmação, a porta anterior volta sozinha em até 2 minutos depois da troca.
              </p>
              {token && (
                <button className="btn primary" onClick={confirm}>
                  Tentar de novo
                </button>
              )}
            </>
          )}
        </div>
      </div>
    </div>
  );
}
