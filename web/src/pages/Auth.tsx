import { FormEvent, useState } from "react";
import { api } from "../api";
import { Alert, Field, Spinner } from "../components/ui";

function Logo({ sub }: { sub: string }) {
  return (
    <div className="logo">
      <img src="/favicon.svg" alt="" />
      <b>Quasar Logs</b>
      <small>{sub}</small>
    </div>
  );
}

export function Login({ onDone }: { onDone: () => void }) {
  const [username, setUsername] = useState("");
  const [password, setPassword] = useState("");
  const [err, setErr] = useState("");
  const [busy, setBusy] = useState(false);

  const submit = async (e: FormEvent) => {
    e.preventDefault();
    setBusy(true);
    setErr("");
    try {
      await api.post("/auth/login", { username, password });
      onDone();
    } catch (e: any) {
      setErr(e.message);
    } finally {
      setBusy(false);
    }
  };

  return (
    <div className="auth">
      <div className="box">
        <Logo sub="Coleta de logs dos equipamentos da rede" />
        <form className="card" onSubmit={submit}>
          {err && <Alert kind="bad">{err}</Alert>}
          <Field label="Usuário">
            <input autoFocus value={username} onChange={(e) => setUsername(e.target.value)} autoComplete="username" />
          </Field>
          <Field label="Senha">
            <input type="password" value={password} onChange={(e) => setPassword(e.target.value)} autoComplete="current-password" />
          </Field>
          <button className="btn primary" disabled={busy || !username || !password}>
            {busy && <Spinner />} Entrar
          </button>
        </form>
      </div>
    </div>
  );
}

export function Setup({ onDone }: { onDone: () => void }) {
  const [f, setF] = useState({ system_name: "Quasar Logs", name: "", username: "admin", password: "", confirm: "" });
  const [err, setErr] = useState("");
  const [busy, setBusy] = useState(false);
  const set = (k: keyof typeof f) => (e: React.ChangeEvent<HTMLInputElement>) => setF({ ...f, [k]: e.target.value });

  const submit = async (e: FormEvent) => {
    e.preventDefault();
    if (f.password !== f.confirm) return setErr("as senhas não conferem");
    setBusy(true);
    setErr("");
    try {
      await api.post("/setup", f);
      onDone();
    } catch (e: any) {
      setErr(e.message);
    } finally {
      setBusy(false);
    }
  };

  return (
    <div className="auth">
      <div className="box">
        <Logo sub="Primeiro acesso: crie o administrador" />
        <form className="card" onSubmit={submit}>
          {err && <Alert kind="bad">{err}</Alert>}
          <Field label="Nome do sistema" hint="Aparece no menu e no título da página. Dá para mudar depois.">
            <input value={f.system_name} onChange={set("system_name")} />
          </Field>
          <Field label="Seu nome">
            <input autoFocus value={f.name} onChange={set("name")} />
          </Field>
          <Field label="Usuário">
            <input value={f.username} onChange={set("username")} autoComplete="username" />
          </Field>
          <Field label="Senha" hint="Mínimo de 8 caracteres.">
            <input type="password" value={f.password} onChange={set("password")} autoComplete="new-password" />
          </Field>
          <Field label="Confirme a senha">
            <input type="password" value={f.confirm} onChange={set("confirm")} autoComplete="new-password" />
          </Field>
          <button className="btn primary" disabled={busy || !f.name || !f.username || !f.password}>
            {busy && <Spinner />} Criar administrador e entrar
          </button>
        </form>
      </div>
    </div>
  );
}
