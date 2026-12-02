import { X } from "lucide-react";
import { useCallback, useEffect, useState } from "react";
import { api } from "../api/client";
import type { Role, Station, User } from "../api/types";
import { fmtDateTime } from "../lib/format";
import { level, ROLE_LABEL, ROLES, useAuth } from "../live/AuthContext";

/**
 * Site users and stations (Site Admin, PLAN.md §18). Accounts are named,
 * never shared. A site admin manages users below their own level; Engineer
 * accounts belong to Norditech. Every change asks for your PIN again and is
 * audited. Control actions work only from approved stations.
 */
export function Users() {
  const { me, can, askPin, controlBlock, refresh } = useAuth();
  const [users, setUsers] = useState<User[] | null>(null);
  const [stations, setStations] = useState<Station[]>([]);
  const [open, setOpen] = useState<User | "new" | null>(null);
  const [msg, setMsg] = useState<{ ok: boolean; text: string } | null>(null);
  const [stationName, setStationName] = useState("");

  const reload = useCallback(() => {
    api.users().then(setUsers).catch((e) => setMsg({ ok: false, text: (e as Error).message }));
    api.stations().then(setStations).catch(() => {});
  }, []);
  useEffect(reload, [reload]);
  if (!can("site_admin")) return <div className="empty">Users and stations need the Site Admin role.</div>;
  const block = controlBlock("site_admin");
  const myLevel = level(me);

  const approve = async () => {
    const pin = await askPin(`Approve this station as "${stationName}" for control actions`);
    if (!pin) return;
    try {
      await api.approveStation(stationName.trim(), pin);
      setMsg({ ok: true, text: `This station is approved as "${stationName.trim()}".` });
      setStationName("");
      reload();
      refresh();
    } catch (e) {
      setMsg({ ok: false, text: (e as Error).message });
    }
  };
  const revoke = async (st: Station) => {
    const pin = await askPin(`Revoke station "${st.name}"`);
    if (!pin) return;
    try {
      await api.revokeStation(st.id, pin);
      reload();
      refresh();
    } catch (e) {
      setMsg({ ok: false, text: (e as Error).message });
    }
  };

  return (
    <>
      {msg && <div className={msg.ok ? "ok-note" : "refusal"}>{msg.text}</div>}
      <div className="panel">
        <div className="panel-head">
          Users
          <span className="spacer" />
          <button className="btn" disabled={!!block} title={block ?? ""} onClick={() => setOpen("new")}>
            New user…
          </button>
        </div>
        {block && <div className="refusal">{block}</div>}
        <table className="list">
          <thead>
            <tr>
              <th>Username</th>
              <th>Name</th>
              <th>Role</th>
              <th>Status</th>
            </tr>
          </thead>
          <tbody>
            {(users ?? []).map((u) => {
              const lv = level({ user: u, station: { approved: true }, idle_timeout_s: 0 });
              const manageable = (lv < myLevel || myLevel === 4) && u.id !== me?.user?.id;
              return (
                <tr key={u.id} className={manageable ? "clickable" : "faint"} onClick={() => manageable && setOpen(u)} title={manageable ? "" : "Your own account, or one at or above your level"}>
                  <td className="num">{u.username}</td>
                  <td>{u.display_name}</td>
                  <td>{lv ? ROLE_LABEL[ROLES[lv - 1]] : "viewer"}</td>
                  <td>
                    {u.disabled ? <span className="tag">disabled</span> : u.must_change_pin ? <span className="tag warn">one-time PIN</span> : "active"}
                  </td>
                </tr>
              );
            })}
          </tbody>
        </table>
      </div>
      <div className="panel">
        <div className="panel-head">Stations</div>
        <div className="panel-body col">
          <p className="muted">
            Control actions (alarms, commands, configuration) work only from approved stations; anywhere else is view only.
            {me?.station.approved
              ? ` This station: approved (${me.station.name}).`
              : " This station isn't approved. Approve it here, at the station itself."}
          </p>
          {!me?.station.approved || me.station.local ? (
            <div className="row">
              <input className="text-in" placeholder="Station name, e.g. Control room 1" value={stationName} onChange={(e) => setStationName(e.target.value)} />
              <button className="btn primary" disabled={!stationName.trim()} onClick={approve}>
                Approve this station
              </button>
            </div>
          ) : null}
          <table className="list">
            <thead>
              <tr>
                <th>Station</th>
                <th>Approved</th>
                <th>Status</th>
                <th />
              </tr>
            </thead>
            <tbody>
              {stations.map((st) => (
                <tr key={st.id} className={st.revoked_at ? "faint" : ""}>
                  <td>{st.name}</td>
                  <td className="muted">
                    {fmtDateTime(st.approved_at)} by {st.approved_by}
                  </td>
                  <td>{st.revoked_at ? `revoked ${fmtDateTime(st.revoked_at)}` : "approved"}</td>
                  <td>
                    {!st.revoked_at && (
                      <button className="btn" disabled={!!block} onClick={() => revoke(st)}>
                        Revoke
                      </button>
                    )}
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      </div>
      {open && (
        <UserDrawer
          user={open === "new" ? null : open}
          myLevel={myLevel}
          onClose={() => setOpen(null)}
          onDone={(text) => {
            setMsg({ ok: true, text });
            reload();
          }}
        />
      )}
    </>
  );
}

function UserDrawer({ user, myLevel, onClose, onDone }: { user: User | null; myLevel: number; onClose: () => void; onDone: (text: string) => void }) {
  const { askPin } = useAuth();
  const top = user ? level({ user, station: { approved: true }, idle_timeout_s: 0 }) : 1;
  const [username, setUsername] = useState("");
  const [name, setName] = useState(user?.display_name ?? "");
  const [role, setRole] = useState<Role | "">(top ? ROLES[top - 1] : "");
  const [error, setError] = useState<string | null>(null);
  const [temp, setTemp] = useState<string | null>(null);
  const grantable = ROLES.slice(0, myLevel);

  const run = async (what: string, f: (pin: string) => Promise<{ user: User; temp_pin?: string }>, done: string) => {
    const pin = await askPin(what);
    if (!pin) return;
    try {
      setError(null);
      const r = await f(pin);
      if (r.temp_pin) setTemp(r.temp_pin);
      else onClose();
      onDone(done);
    } catch (e) {
      setError((e as Error).message);
    }
  };

  return (
    <>
      <div className="drawer-backdrop" onClick={onClose} />
      <aside className="drawer" aria-label={user ? `User ${user.username}` : "New user"}>
        <div className="drawer-head">
          <h2 style={{ flex: 1 }}>{user ? user.username : "New user"}</h2>
          <button className="icon-btn" onClick={onClose} aria-label="Close">
            <X size={16} />
          </button>
        </div>
        <div className="drawer-body">
          {temp ? (
            <div className="ok-note">
              One-time PIN: <b className="num">{temp}</b>. Give it to the user in person; it is shown only now, and they must choose their own PIN at
              first sign-on.
            </div>
          ) : (
            <>
              {!user && (
                <label className="field">
                  Username (lower case)
                  <input value={username} onChange={(e) => setUsername(e.target.value.toLowerCase())} />
                </label>
              )}
              <label className="field">
                Name (accounts are named, never shared)
                <input value={name} onChange={(e) => setName(e.target.value)} />
              </label>
              <label className="field">
                Role
                <select value={role} onChange={(e) => setRole(e.target.value as Role | "")}>
                  <option value="">viewer only (no control)</option>
                  {grantable.map((r) => (
                    <option key={r} value={r}>
                      {ROLE_LABEL[r]}
                    </option>
                  ))}
                </select>
              </label>
              <div className="row">
                {user ? (
                  <>
                    <button
                      className="btn primary"
                      onClick={() =>
                        run(`Change ${user.username}`, (pin) => api.updateUser(user.id, { display_name: name, roles: role, pin }), `${user.username} updated.`)
                      }
                    >
                      Save
                    </button>
                    <button
                      className="btn"
                      onClick={() =>
                        run(
                          `${user.disabled ? "Enable" : "Disable"} ${user.username}`,
                          (pin) => api.updateUser(user.id, { disabled: !user.disabled, pin }),
                          `${user.username} ${user.disabled ? "enabled" : "disabled"}.`,
                        )
                      }
                    >
                      {user.disabled ? "Enable" : "Disable"}
                    </button>
                    <button className="btn" onClick={() => run(`Reset ${user.username}'s PIN`, (pin) => api.resetPin(user.id, pin), `${user.username}'s PIN reset.`)}>
                      Reset PIN
                    </button>
                  </>
                ) : (
                  <button
                    className="btn primary"
                    disabled={!username || !name}
                    onClick={() =>
                      run(`Create user ${username}`, (pin) => api.createUser({ username, display_name: name, roles: role, pin }), `Created ${username}.`)
                    }
                  >
                    Create
                  </button>
                )}
              </div>
            </>
          )}
          {error && <div className="refusal">{error}</div>}
        </div>
      </aside>
    </>
  );
}
