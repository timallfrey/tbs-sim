import { StrictMode } from "react";
import { createRoot } from "react-dom/client";
import { BrowserRouter } from "react-router-dom";
import { App } from "./App";
import { AuthProvider, useAuth } from "./live/AuthContext";
import { LiveProvider } from "./live/LiveContext";
import "./styles.css";

/** The live feed reconnects (and reloads config) when the logged-in user changes. */
function Live() {
  const { me } = useAuth();
  if (!me) return null;
  return (
    <LiveProvider key={me.user?.id ?? "anon"}>
      <App />
    </LiveProvider>
  );
}

createRoot(document.getElementById("root")!).render(
  <StrictMode>
    <BrowserRouter>
      <AuthProvider>
        <Live />
      </AuthProvider>
    </BrowserRouter>
  </StrictMode>,
);
