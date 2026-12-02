import { KeyRound, LogIn, LogOut, MonitorCheck, MonitorX, User } from "lucide-react";
import { useState } from "react";
import type { Role } from "../api/types";
import { level, ROLE_LABEL, ROLES, useAuth } from "../live/AuthContext";

/**
 * Top-bar sign-on state: this station's approval, then sign on (username +
 * PIN) or the signed-on user, their role, change PIN and sign off. Signing
 * off returns to viewing. After a PIN reset the user must choose a new PIN
 * before anything else.
 */
export function UserMenu() {
  const { me, login, logout } = useAuth();
  const [open, setOpen] = useState<"signon" | "pin" | null>(null);
  const station = me?.station;
  const stationPill = station && (
    <span className={`pill ${station.approved ? "" : "warn"}`} title={station.approved ? `Approved station: ${station.name}` : "This station isn't approved for control: view only"}>
      {station.approved ? <MonitorCheck size={13} /> : <MonitorX size={13} />}
      {station.approved ? "Control" : "View only"}
    </span>
  );

  if (me?.user) {
    const top = level(me);
    const forced = !!me.user.must_change_pin;
    return (
      <>
        {stationPill}
        <span className="pill" title={`Roles: ${me.user.roles.join(", ")}`}>
          <User size={13} /> {me.user.display_name}
          <span className="faint">{top ? ROLE_LABEL[ROLES[top - 1] as Role] : ""}</span>
          <button className="icon-btn" style={{ border: "none", padding: 0 }} onClick={() => setOpen("pin")} aria-label="Change PIN" title="Change PIN">
            <KeyRound size={13} />
          </button>
          <button className="icon-btn" style={{ border: "none", padding: 0 }} onClick={() => logout()} aria-label="Sign off" title="Sign off (back to viewing)">
            <LogOut size={13} />
          </button>
        </span>
        {(open === "pin" || forced) && <ChangePin forced={forced} onClose={() => setOpen(null)} />}
      </>
    );
  }
  return (
    <>
      {stationPill}
      <button className="pill" onClick={() => setOpen("signon")} style={{ cursor: "pointer" }}>
        <LogIn size={13} /> Sign on
      </button>
      {open === "signon" && <SignOn onClose={() => setOpen(null)} login={login} />}
    </>
  );
}

function SignOn({ onClose, login }: { onClose: () => void; login: (u: string, p: string) => Promise<void> }) {
  const [username, setUsername] = useState("");
  const [pin, setPin] = useState("");
  const [error, setError] = useState<string | null>(null);
  return (
    <div className="modal-backdrop" onClick={onClose}>
      <form
        className="modal"
        onClick={(e) => e.stopPropagation()}
        onSubmit={async (e) => {
          e.preventDefault();
          try {
            setError(null);
            await login(username.trim(), pin);
            onClose();
          } catch (err) {
            setError((err as Error).message);
            setPin("");
          }
        }}
      >
        <h2>Sign on</h2>
        <label>
          Username
          <input className="text-in" autoFocus value={username} onChange={(e) => setUsername(e.target.value)} autoComplete="username" />
        </label>
        <label>
          PIN
          <input className="text-in" type="password" inputMode="numeric" value={pin} onChange={(e) => setPin(e.target.value)} autoComplete="current-password" />
        </label>
        {error && <div style={{ color: "var(--bad)" }}>{error}</div>}
        <div style={{ display: "flex", gap: 8, justifyContent: "flex-end" }}>
          <button type="button" className="btn" onClick={onClose}>
            Cancel
          </button>
          <button type="submit" className="btn primary" disabled={!username || !pin}>
            Sign on
          </button>
        </div>
      </form>
    </div>
  );
}

function ChangePin({ forced, onClose }: { forced: boolean; onClose: () => void }) {
  const { changePin, logout } = useAuth();
  const [old, setOld] = useState("");
  const [pin, setPin] = useState("");
  const [again, setAgain] = useState("");
  const [error, setError] = useState<string | null>(null);
  return (
    <div className="modal-backdrop" onClick={forced ? undefined : onClose}>
      <form
        className="modal"
        onClick={(e) => e.stopPropagation()}
        onSubmit={async (e) => {
          e.preventDefault();
          if (pin !== again) return setError("The new PINs don't match.");
          try {
            setError(null);
            await changePin(old, pin);
            onClose();
          } catch (err) {
            setError((err as Error).message);
          }
        }}
      >
        <h2>{forced ? "Choose your PIN" : "Change your PIN"}</h2>
        {forced && <div className="muted">Your PIN was set for you. Choose your own before doing anything else.</div>}
        <label>
          {forced ? "One-time PIN" : "Current PIN"}
          <input className="text-in" type="password" inputMode="numeric" autoFocus value={old} onChange={(e) => setOld(e.target.value)} />
        </label>
        <label>
          New PIN (6–12 digits)
          <input className="text-in" type="password" inputMode="numeric" value={pin} onChange={(e) => setPin(e.target.value)} autoComplete="new-password" />
        </label>
        <label>
          New PIN again
          <input className="text-in" type="password" inputMode="numeric" value={again} onChange={(e) => setAgain(e.target.value)} autoComplete="new-password" />
        </label>
        {error && <div style={{ color: "var(--bad)" }}>{error}</div>}
        <div style={{ display: "flex", gap: 8, justifyContent: "flex-end" }}>
          <button type="button" className="btn" onClick={() => (forced ? logout() : onClose())}>
            {forced ? "Sign off" : "Cancel"}
          </button>
          <button type="submit" className="btn primary" disabled={!old || !pin || !again}>
            Set PIN
          </button>
        </div>
      </form>
    </div>
  );
}
