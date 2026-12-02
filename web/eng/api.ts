import type { Design, Preview, ScenarioInfo, SimReport, Spec } from "./types";

async function call<T>(method: string, path: string, body?: unknown): Promise<T> {
  const r = await fetch(path, {
    method,
    headers: body === undefined ? undefined : { "Content-Type": "application/json" },
    body: body === undefined ? undefined : JSON.stringify(body),
  });
  if (!r.ok) {
    const e = await r.json().catch(() => ({}));
    throw new Error(e.error ?? `${r.status} ${r.statusText}`);
  }
  return r.json() as Promise<T>;
}

export const api = {
  designs: () => call<Design[]>("GET", "/api/designs"),
  specs: () => call<string[]>("GET", "/api/specs"),
  spec: (name: string) => call<Spec>("GET", `/api/specs/${encodeURIComponent(name)}`),
  saveSpec: (name: string, s: Spec) => call<{ saved: string }>("PUT", `/api/specs/${encodeURIComponent(name)}`, s),
  preview: (s: Spec) => call<Preview>("POST", "/api/preview", s),
  scenarios: () => call<ScenarioInfo[]>("GET", "/api/scenarios"),
  simtest: (spec: Spec, scenario: string, duration: string) => call<SimReport>("POST", "/api/simtest", { spec, scenario, duration }),
  /** Signs a package and saves it as a download. */
  export: async (spec: Spec, note: string) => {
    const r = await fetch("/api/export", { method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify({ spec, note }) });
    if (!r.ok) {
      const e = await r.json().catch(() => ({}));
      throw new Error(e.error ?? `${r.status} ${r.statusText}`);
    }
    const name = /filename="([^"]+)"/.exec(r.headers.get("Content-Disposition") ?? "")?.[1] ?? "package.tbspkg";
    const url = URL.createObjectURL(await r.blob());
    const a = document.createElement("a");
    a.href = url;
    a.download = name;
    a.click();
    URL.revokeObjectURL(url);
    return name;
  },
};
