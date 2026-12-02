import { defineConfig } from "vite";
import react from "@vitejs/plugin-react";

// The Norditech Engineering Tool (PLAN.md §16): a second entry in this
// package, built separately so the site HMI never contains it. It shares
// src/pid (the P&ID renderer) and the stylesheet with the HMI.
const api = process.env.TBS_ENG_API ?? "http://127.0.0.1:8092";

export default defineConfig({
  root: "eng",
  plugins: [react()],
  build: { outDir: "../dist-eng", emptyOutDir: true },
  server: { port: 5174, proxy: { "/api": api } },
});
