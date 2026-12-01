import { LogIn, LogOut, User } from "lucide-react";
import { useState } from "react";
import { useAuth } from "../live/AuthContext";

/** Top-bar login state: log in (dialog) or the user with their roles and a log-out button. */
export function UserMenu() {
  const { me, login, logout } = useAuth();
  const [open, setOpen] = useState(false);
  const [username, setUsername] = useState("");
  const [password, setPassword] = useState("");
  const [error, setError] = useState<string | null>(null);

  if (me?.user) {
    return (
      <span className="pill" title={`Roles: ${me.user.roles.join(", ")}`}>
        <User size={13} /> {me.user.display_name}
        <button className="icon-btn" style={{ border: "none", padding: 0 }} onClick={() => logout()} aria-label="Log out">
          <LogOut size={13} />
        </button>
      </span>
    );
  }
  return (
    <>
      <button className="pill" onClick={() => setOpen(true)} style={{ cursor: "pointer" }}>
        <LogIn size={13} /> Log in
      </button>
      {open && (
        <div className="modal-backdrop" onClick={() => setOpen(false)}>
          <form
            className="modal"
            onClick={(e) => e.stopPropagation()}
            onSubmit={async (e) => {
              e.preventDefault();
              try {
                setError(null);
                await login(username, password);
                setOpen(false);
                setPassword("");
              } catch (err) {
                setError((err as Error).message);
              }
            }}
          >
            <h2>Log in</h2>
            <label>
              Username
              <input className="text-in" autoFocus value={username} onChange={(e) => setUsername(e.target.value)} autoComplete="username" />
            </label>
            <label>
              Password
              <input className="text-in" type="password" value={password} onChange={(e) => setPassword(e.target.value)} autoComplete="current-password" />
            </label>
            {error && <div style={{ color: "var(--bad)" }}>{error}</div>}
            <div style={{ display: "flex", gap: 8, justifyContent: "flex-end" }}>
              <button type="button" className="btn" onClick={() => setOpen(false)}>
                Cancel
              </button>
              <button type="submit" className="btn primary">
                Log in
              </button>
            </div>
          </form>
        </div>
      )}
    </>
  );
}
