import { createContext, useCallback, useContext, useEffect, useState, type ReactNode } from "react";
import { api } from "../api/client";
import type { Me } from "../api/types";

interface Auth {
  me: Me | null;
  /** Whether the logged-in user holds a role (admin holds all; any role includes view). */
  can: (role: "view" | "operate" | "configure" | "engineer") => boolean;
  login: (username: string, password: string) => Promise<void>;
  logout: () => Promise<void>;
}

const AuthCtx = createContext<Auth>({ me: null, can: () => false, login: async () => {}, logout: async () => {} });

export function roleCheck(me: Me | null, role: string): boolean {
  const roles = me?.user?.disabled ? [] : (me?.user?.roles ?? []);
  if (roles.includes("admin") || roles.includes(role)) return true;
  if (role === "view") return roles.length > 0 || !!me?.public_view;
  return false;
}

export function AuthProvider({ children }: { children: ReactNode }) {
  const [me, setMe] = useState<Me | null>(null);
  useEffect(() => {
    api.me().then(setMe).catch(() => setMe({ user: null, public_view: false }));
  }, []);
  const login = useCallback(async (u: string, p: string) => setMe(await api.login(u, p)), []);
  const logout = useCallback(async () => setMe(await api.logout()), []);
  const can = useCallback((role: "view" | "operate" | "configure" | "engineer") => roleCheck(me, role), [me]);
  return <AuthCtx.Provider value={{ me, can, login, logout }}>{children}</AuthCtx.Provider>;
}

export const useAuth = () => useContext(AuthCtx);
