import { createContext, useCallback, useContext, useEffect, useRef, useState, type ReactNode } from "react";
import { api } from "../api/client";
import type { Me, Role } from "../api/types";

/** Roles, lowest first: each includes the ones before it (PLAN.md §18). */
export const ROLES: Role[] = ["operator", "technician", "site_admin", "engineer"];
export const ROLE_LABEL: Record<Role, string> = { operator: "Operator", technician: "Technician", site_admin: "Site Admin", engineer: "Engineer" };
const LEGACY: Record<string, Role> = { operate: "technician", configure: "site_admin", admin: "engineer" };

interface Auth {
  me: Me | null;
  /** Whether the signed-on user holds a role (or one above it). Viewing needs none. */
  can: (role: Role) => boolean;
  /** can(role), at an approved station, with the user's own PIN: what control actions need. */
  canControl: (role: Role) => boolean;
  /** Why control isn't available here, or null. */
  controlBlock: (role: Role) => string | null;
  login: (username: string, pin: string) => Promise<void>;
  logout: () => Promise<void>;
  changePin: (old: string, pin: string) => Promise<void>;
  refresh: () => void;
  /** Asks for the user's PIN again for a privileged action; null if cancelled. */
  askPin: (what: string) => Promise<string | null>;
}

const AuthCtx = createContext<Auth>({
  me: null,
  can: () => false,
  canControl: () => false,
  controlBlock: () => "Sign on to do this.",
  login: async () => {},
  logout: async () => {},
  changePin: async () => {},
  refresh: () => {},
  askPin: async () => null,
});

export function level(me: Me | null): number {
  if (!me?.user || me.user.disabled) return 0;
  return Math.max(0, ...me.user.roles.map((r) => ROLES.indexOf(LEGACY[r] ?? (r as Role)) + 1));
}

export function roleCheck(me: Me | null, role: Role): boolean {
  return level(me) >= ROLES.indexOf(role) + 1;
}

export function controlBlockOf(me: Me | null, role: Role): string | null {
  if (!me?.user) return "View only: sign on to do this.";
  if (!roleCheck(me, role)) return `View only: this needs the ${ROLE_LABEL[role]} role.`;
  if (me.user.must_change_pin) return "Choose your own PIN first (your PIN was reset).";
  if (!me.station.approved) return "This station isn't approved for control actions: view only.";
  return null;
}

/**
 * The signed-on user and this station. Viewing never needs a sign-on;
 * signing off, or the inactivity timeout, returns the station to viewing,
 * never to a sign-on screen (PLAN.md §18).
 */
export function AuthProvider({ children }: { children: ReactNode }) {
  const [me, setMe] = useState<Me | null>(null);
  const [prompt, setPrompt] = useState<{ what: string; resolve: (pin: string | null) => void } | null>(null);
  const lastActive = useRef(Date.now());

  const refresh = useCallback((poll = false) => {
    api
      .me(poll)
      .then(setMe)
      .catch(() => setMe((m) => m ?? { user: null, station: { approved: false }, idle_timeout_s: 900 }));
  }, []);
  useEffect(() => refresh(), [refresh]);

  // Inactivity: the server expires the session; check it shortly after the
  // timeout, and now and then in case it ended elsewhere (reset, disabled).
  useEffect(() => {
    if (!me?.user) return;
    const touch = () => (lastActive.current = Date.now());
    const evs = ["pointerdown", "keydown", "wheel"] as const;
    evs.forEach((e) => window.addEventListener(e, touch, { passive: true }));
    // Activity here counts as activity on the server (a non-poll check
    // extends the session); an idle station only polls, and lapses.
    let lastCheck = Date.now();
    const t = setInterval(() => {
      refresh(lastActive.current <= lastCheck);
      lastCheck = Date.now();
    }, 30_000);
    return () => {
      evs.forEach((e) => window.removeEventListener(e, touch));
      clearInterval(t);
    };
  }, [me?.user, me?.idle_timeout_s, refresh]);

  const login = useCallback(async (u: string, p: string) => setMe(await api.login(u, p)), []);
  const logout = useCallback(async () => setMe(await api.logout()), []);
  const changePin = useCallback(async (o: string, p: string) => setMe(await api.changePin(o, p)), []);
  const can = useCallback((role: Role) => roleCheck(me, role), [me]);
  const controlBlock = useCallback((role: Role) => controlBlockOf(me, role), [me]);
  const canControl = useCallback((role: Role) => controlBlockOf(me, role) === null, [me]);
  const askPin = useCallback((what: string) => new Promise<string | null>((resolve) => setPrompt({ what, resolve })), []);

  return (
    <AuthCtx.Provider value={{ me, can, canControl, controlBlock, login, logout, changePin, refresh: () => refresh(), askPin }}>
      {children}
      {prompt && (
        <PinPrompt
          what={prompt.what}
          onDone={(pin) => {
            prompt.resolve(pin);
            setPrompt(null);
          }}
        />
      )}
    </AuthCtx.Provider>
  );
}

function PinPrompt({ what, onDone }: { what: string; onDone: (pin: string | null) => void }) {
  const [pin, setPin] = useState("");
  return (
    <div className="modal-backdrop" onClick={() => onDone(null)}>
      <form
        className="modal"
        onClick={(e) => e.stopPropagation()}
        onSubmit={(e) => {
          e.preventDefault();
          onDone(pin);
        }}
      >
        <h2>Enter your PIN</h2>
        <div className="muted">{what}</div>
        <label>
          PIN
          <input className="text-in" type="password" inputMode="numeric" autoComplete="off" autoFocus value={pin} onChange={(e) => setPin(e.target.value)} />
        </label>
        <div style={{ display: "flex", gap: 8, justifyContent: "flex-end" }}>
          <button type="button" className="btn" onClick={() => onDone(null)}>
            Cancel
          </button>
          <button type="submit" className="btn primary" disabled={!pin}>
            Confirm
          </button>
        </div>
      </form>
    </div>
  );
}

export const useAuth = () => useContext(AuthCtx);
