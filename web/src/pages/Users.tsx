import { useMemo, useState } from "react";
import { KeyRound, Pencil, Plus, Trash2 } from "lucide-react";
import { api, fmtDateTime, matchText, User } from "../api";
import { Alert, Check, Field, Loading, Modal, NoResults, SearchBar, Spinner, useConfirm, useLoad, useMeta, useSort, useToast } from "../components/ui";

export function UsersTab() {
  const { meta } = useMeta();
  const toast = useToast();
  const { ask, dialog } = useConfirm();
  const { data, error, reload } = useLoad(() => api.get<User[]>("/users"));
  const [edit, setEdit] = useState<User | "new" | null>(null);
  const [pw, setPw] = useState<User | null>(null);
  const [q, setQ] = useState("");
  const [role, setRole] = useState("");
  const [act, setAct] = useState("");
  const filtered = useMemo(
    () => (data ?? []).filter((u) => matchText(q, u.name, u.username) && (!role || u.role === role) && (!act || String(u.active) === act)),
    [data, q, role, act],
  );
  const { sorted, th } = useSort(
    filtered,
    { key: "name", dir: 1 },
    {
      name: (u) => u.name.toLowerCase(),
      username: (u) => u.username.toLowerCase(),
      role: (u) => u.role,
      active: (u) => (u.active ? 0 : 1),
      last: (u) => (u.last_login_at ? -new Date(u.last_login_at).getTime() : null),
    },
  );

  const remove = async (u: User) => {
    if (
      !(await ask(
        <>
          Excluir o usuário <b>{u.username}</b>?
        </>,
        true,
      ))
    )
      return;
    try {
      await api.del(`/users/${u.id}`);
      toast("ok", "Usuário excluído");
      reload();
    } catch (e: any) {
      toast("err", e.message);
    }
  };

  return (
    <>
      <div className="row between" style={{ marginBottom: 12 }}>
        <span className="hint">
          <b>Administrador</b>: tudo, inclusive configurações. <b>Operador</b>: consulta, filtra e exporta logs.
        </span>
        <button className="btn primary" onClick={() => setEdit("new")}>
          <Plus size={15} /> Novo usuário
        </button>
      </div>
      <SearchBar value={q} onChange={setQ} placeholder="Pesquisar nome ou usuário..." shown={sorted.length} total={data?.length ?? 0}>
        <select value={role} onChange={(e) => setRole(e.target.value)}>
          <option value="">Todos os perfis</option>
          <option value="admin">Administrador</option>
          <option value="operator">Operador</option>
        </select>
        <select value={act} onChange={(e) => setAct(e.target.value)}>
          <option value="">Toda situação</option>
          <option value="true">Ativo</option>
          <option value="false">Bloqueado</option>
        </select>
      </SearchBar>
      {error && <Alert kind="bad">{error}</Alert>}
      <div className="card" style={{ padding: 0 }}>
        {!data ? (
          error ? <div className="empty">Não foi possível carregar. Tente atualizar a página.</div> : <Loading />
        ) : sorted.length === 0 ? (
          <NoResults
            onClear={() => {
              setQ("");
              setRole("");
              setAct("");
            }}
          />
        ) : (
          <table className="tbl">
            <thead>
              <tr>
                {th("name", "Nome")}
                {th("username", "Usuário")}
                {th("role", "Perfil")}
                {th("active", "Situação")}
                {th("last", "Último acesso")}
                <th />
              </tr>
            </thead>
            <tbody>
              {sorted.map((u) => (
                <tr key={u.id}>
                  <td>{u.name}</td>
                  <td className="mono">{u.username}</td>
                  <td>{u.role === "admin" ? <span className="badge info">Administrador</span> : <span className="badge muted">Operador</span>}</td>
                  <td>{u.active ? <span className="badge ok">Ativo</span> : <span className="badge bad">Bloqueado</span>}</td>
                  <td>{fmtDateTime(u.last_login_at, false)}</td>
                  <td className="right nowrap">
                    <button className="btn ghost sm" title="Redefinir senha" onClick={() => setPw(u)}>
                      <KeyRound size={14} />
                    </button>
                    <button className="btn ghost sm" title="Editar" onClick={() => setEdit(u)}>
                      <Pencil size={14} />
                    </button>
                    {u.id !== meta?.user.id && (
                      <button className="btn ghost sm danger" title="Excluir" onClick={() => remove(u)}>
                        <Trash2 size={14} />
                      </button>
                    )}
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        )}
      </div>
      {edit && (
        <UserModal
          user={edit === "new" ? null : edit}
          onClose={() => setEdit(null)}
          onSaved={() => {
            setEdit(null);
            reload();
          }}
        />
      )}
      {pw && <ResetPassword user={pw} onClose={() => setPw(null)} />}
      {dialog}
    </>
  );
}

function UserModal({ user, onClose, onSaved }: { user: User | null; onClose: () => void; onSaved: () => void }) {
  const { meta } = useMeta();
  // a própria conta não pode se desativar nem deixar de ser administradora (ficaria trancada para fora)
  const self = !!user && user.id === meta?.user.id;
  const toast = useToast();
  const [f, setF] = useState({
    name: user?.name ?? "",
    username: user?.username ?? "",
    password: "",
    role: user?.role ?? "operator",
    active: user?.active ?? true,
  });
  const [err, setErr] = useState("");
  const [busy, setBusy] = useState(false);
  const save = async () => {
    setBusy(true);
    setErr("");
    try {
      if (user) await api.put(`/users/${user.id}`, { name: f.name, role: f.role, active: f.active });
      else await api.post("/users", f);
      toast("ok", "Usuário salvo");
      onSaved();
    } catch (e: any) {
      setErr(e.message);
    } finally {
      setBusy(false);
    }
  };
  return (
    <Modal
      title={user ? `Editar ${user.username}` : "Novo usuário"}
      onClose={onClose}
      footer={
        <>
          <button className="btn" onClick={onClose}>
            Cancelar
          </button>
          <button className="btn primary" onClick={save} disabled={busy}>
            {busy && <Spinner size={14} />} Salvar
          </button>
        </>
      }
    >
      {err && <Alert kind="bad">{err}</Alert>}
      <Field label="Nome">
        <input value={f.name} onChange={(e) => setF({ ...f, name: e.target.value })} autoFocus />
      </Field>
      {!user && (
        <>
          <Field label="Usuário (login)">
            <input value={f.username} onChange={(e) => setF({ ...f, username: e.target.value })} />
          </Field>
          <Field label="Senha" hint="Mínimo de 8 caracteres.">
            <input type="password" value={f.password} onChange={(e) => setF({ ...f, password: e.target.value })} autoComplete="new-password" />
          </Field>
        </>
      )}
      <Field label="Perfil">
        <select value={f.role} onChange={(e) => setF({ ...f, role: e.target.value as User["role"] })} disabled={self}>
          <option value="operator">Operador (consulta)</option>
          <option value="admin">Administrador</option>
        </select>
      </Field>
      {user && !self && <Check label="Ativo (pode fazer login)" checked={f.active} onChange={(v) => setF({ ...f, active: v })} />}
      {self && <p className="hint">Esta é a sua conta: o perfil e a situação só podem ser mudados por outro administrador.</p>}
    </Modal>
  );
}

function ResetPassword({ user, onClose }: { user: User; onClose: () => void }) {
  const toast = useToast();
  const [p, setP] = useState("");
  const [err, setErr] = useState("");
  const save = async () => {
    try {
      await api.put(`/users/${user.id}/password`, { password: p });
      toast("ok", "Senha redefinida");
      onClose();
    } catch (e: any) {
      setErr(e.message);
    }
  };
  return (
    <Modal
      title={`Nova senha para ${user.username}`}
      onClose={onClose}
      footer={
        <>
          <button className="btn" onClick={onClose}>
            Cancelar
          </button>
          <button className="btn primary" onClick={save} disabled={p.length < 8}>
            Salvar
          </button>
        </>
      }
    >
      {err && <Alert kind="bad">{err}</Alert>}
      <Field label="Nova senha" hint="Mínimo de 8 caracteres.">
        <input type="password" value={p} onChange={(e) => setP(e.target.value)} autoFocus autoComplete="new-password" />
      </Field>
    </Modal>
  );
}

export function ChangePassword({ onClose }: { onClose: () => void }) {
  const toast = useToast();
  const [f, setF] = useState({ current: "", new: "", confirm: "" });
  const [err, setErr] = useState("");
  const save = async () => {
    if (f.new !== f.confirm) return setErr("as senhas novas não conferem");
    try {
      await api.put("/auth/password", { current: f.current, new: f.new });
      toast("ok", "Senha alterada");
      onClose();
    } catch (e: any) {
      setErr(e.message);
    }
  };
  return (
    <Modal
      title="Trocar minha senha"
      onClose={onClose}
      footer={
        <>
          <button className="btn" onClick={onClose}>
            Cancelar
          </button>
          <button className="btn primary" onClick={save} disabled={!f.current || f.new.length < 8}>
            Salvar
          </button>
        </>
      }
    >
      {err && <Alert kind="bad">{err}</Alert>}
      <Field label="Senha atual">
        <input type="password" value={f.current} onChange={(e) => setF({ ...f, current: e.target.value })} autoFocus autoComplete="current-password" />
      </Field>
      <Field label="Nova senha" hint="Mínimo de 8 caracteres.">
        <input type="password" value={f.new} onChange={(e) => setF({ ...f, new: e.target.value })} autoComplete="new-password" />
      </Field>
      <Field label="Confirme a nova senha">
        <input type="password" value={f.confirm} onChange={(e) => setF({ ...f, confirm: e.target.value })} autoComplete="new-password" />
      </Field>
    </Modal>
  );
}
