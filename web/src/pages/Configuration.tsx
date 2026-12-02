import { X } from "lucide-react";
import { useCallback, useEffect, useRef, useState } from "react";
import { api } from "../api/client";
import type { ConfigChange, ConfigPackage, PackageDetail } from "../api/types";
import { fmtDateTime } from "../lib/format";
import { useAuth } from "../live/AuthContext";
import { useLive } from "../live/LiveContext";

const STATE_CLASS: Record<ConfigPackage["state"], string> = { active: "ok", approved: "warn", imported: "", superseded: "faint" };

/**
 * Configuration (Engineer): the signed config packages installed on this
 * site and their review state (PLAN.md §15). Engineering config changes only
 * here: install a package, review what it changes, approve, activate.
 */
export function Configuration() {
  const live = useLive();
  const { can, controlBlock } = useAuth();
  const [list, setList] = useState<ConfigPackage[] | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [open, setOpen] = useState<number | null>(null);
  const [busy, setBusy] = useState(false);
  const file = useRef<HTMLInputElement>(null);
  const cfg = live.state?.config;

  const reload = useCallback(() => {
    api.packages().then(setList).catch((e) => setError((e as Error).message));
  }, []);
  useEffect(reload, [reload, cfg?.package?.id]);

  if (!can("engineer")) return <div className="empty">Configuration needs the engineer role.</div>;
  const block = controlBlock("engineer");

  const install = async (f: File) => {
    setBusy(true);
    setError(null);
    try {
      const p = await api.importPackage(f);
      reload();
      setOpen(p.id);
    } catch (e) {
      setError((e as Error).message);
    } finally {
      setBusy(false);
      if (file.current) file.current.value = "";
    }
  };

  return (
    <>
      <div className="panel">
        <div className="panel-head">
          Active configuration
          <span style={{ flex: 1 }} />
          <input ref={file} type="file" accept=".tbspkg" hidden onChange={(e) => e.target.files?.[0] && install(e.target.files[0])} />
          <button className="btn" disabled={busy} onClick={() => file.current?.click()}>
            {busy ? "Checking…" : "Install a package…"}
          </button>
        </div>
        <dl className="kv" style={{ padding: "10px 14px" }}>
          <dt>Package</dt>
          <dd>{cfg?.package ? `#${cfg.package.id} · config v${cfg.package.version}` : "none (bare config)"}</dd>
          <dt>Design</dt>
          <dd>{cfg?.package?.design ?? "—"}</dd>
          <dt>Activated</dt>
          <dd>{cfg?.package?.activated_at ? `${fmtDateTime(cfg.package.activated_at)} by ${cfg.package.activated_by}` : "—"}</dd>
          <dt>PLC</dt>
          <dd>
            {cfg ? (cfg.in_sync ? `in sync: v${cfg.plc_version} checksum ${cfg.plc_checksum}, program v${cfg.program_version}` : (cfg.mismatch ?? "not in sync")) : "—"}
          </dd>
        </dl>
        {cfg?.activating && (
          <div className="maint-banner" role="status">
            {cfg.activating}
          </div>
        )}
        {block && <div className="refusal">{block} Packages can be reviewed here but not installed or activated.</div>}
        {error && (
          <div className="refusal" role="alert">
            {error}
          </div>
        )}
      </div>
      <div className="panel">
        <div className="panel-head">Packages</div>
        {!list ? (
          <div className="empty">Loading…</div>
        ) : !list.length ? (
          <div className="empty">No packages yet.</div>
        ) : (
          <table className="list">
            <thead>
              <tr>
                <th>#</th>
                <th>Config</th>
                <th>State</th>
                <th>Design</th>
                <th>Imported</th>
                <th>Approved</th>
                <th>Activated</th>
              </tr>
            </thead>
            <tbody>
              {list.map((p) => (
                <tr key={p.id} className="clickable" onClick={() => setOpen(p.id)}>
                  <td className="num">{p.id}</td>
                  <td className="num">v{p.config_version}</td>
                  <td>
                    <span className={`tag ${STATE_CLASS[p.state]}`}>{p.state}</span>
                  </td>
                  <td>{p.design}</td>
                  <td className="muted">
                    {fmtDateTime(p.imported_at)} · {p.imported_by}
                  </td>
                  <td className="muted">{p.approved_at ? `${fmtDateTime(p.approved_at)} · ${p.approved_by}` : ""}</td>
                  <td className="muted">{p.activated_at ? `${fmtDateTime(p.activated_at)} · ${p.activated_by}` : ""}</td>
                </tr>
              ))}
            </tbody>
          </table>
        )}
      </div>
      {open !== null && (
        <PackageDrawer
          key={open}
          id={open}
          onClose={() => setOpen(null)}
          onChanged={reload}
        />
      )}
    </>
  );
}

/** One package: what it is, what it changes, and approve / activate. */
function PackageDrawer({ id, onClose, onChanged }: { id: number; onClose: () => void; onChanged: () => void }) {
  const live = useLive();
  const [d, setD] = useState<PackageDetail | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [pin, setPin] = useState("");
  const [busy, setBusy] = useState<string | null>(null);
  const [done, setDone] = useState<string | null>(null);

  const load = useCallback(() => {
    api.packageDetail(id).then(setD).catch((e) => setError((e as Error).message));
  }, [id]);
  useEffect(load, [load, live.state?.config.package?.id]);

  const act = async (what: "approve" | "activate") => {
    setBusy(what);
    setError(null);
    setDone(null);
    try {
      if (what === "approve") await api.approvePackage(id);
      else await api.activatePackage(id, pin);
      setDone(what === "approve" ? "Approved." : "Activated: the PLC confirmed the new version and checksum.");
      setPin("");
      onChanged();
      load();
    } catch (e) {
      setError((e as Error).message);
    } finally {
      setBusy(null);
    }
  };

  const p = d?.package;
  const m = d?.manifest;
  const sections = d ? [...new Set(d.changes.map((c) => c.section))] : [];
  return (
    <>
      <div className="drawer-backdrop" onClick={onClose} />
      <aside className="drawer" aria-label={`Config package ${id}`}>
        <div className="drawer-head">
          <div style={{ flex: 1 }}>
            <h2>
              Package #{id}
              {p && <span className={`tag ${STATE_CLASS[p.state]}`} style={{ marginLeft: 8 }}>{p.state}</span>}
            </h2>
            {m && (
              <div className="muted">
                {m.site_name} · config v{m.config_version} · program v{m.program_version}
              </div>
            )}
          </div>
          <button className="icon-btn" onClick={onClose} aria-label="Close">
            <X size={16} />
          </button>
        </div>
        <div className="drawer-body">
          {!d && !error && <div className="empty">Loading…</div>}
          {m && p && (
            <dl className="kv">
              <dt>Design</dt>
              <dd>{p.design}</dd>
              <dt>Built</dt>
              <dd>
                {fmtDateTime(m.created_at)} by {m.created_by} with {m.tool}
              </dd>
              <dt>Signed by key</dt>
              <dd className="num">{p.key_id}</dd>
              <dt>Parameters</dt>
              <dd className="num">checksum {m.params_checksum}</dd>
              {m.note && (
                <>
                  <dt>Note</dt>
                  <dd>{m.note}</dd>
                </>
              )}
            </dl>
          )}
          {d?.problem && (
            <div className="refusal" role="alert">
              This package can't be used now: {d.problem}
            </div>
          )}
          {d && d.warnings.length > 0 && (
            <div>
              <h3>Warnings</h3>
              <ul>
                {d.warnings.map((w) => (
                  <li key={w} className="muted">
                    {w}
                  </li>
                ))}
              </ul>
            </div>
          )}
          {d && (
            <div>
              <h3>What it changes{p?.state === "active" ? "" : " from the running config"}</h3>
              {!d.changes.length ? (
                <p className="muted">Nothing: it is the running config.</p>
              ) : (
                sections.map((s) => <ChangeTable key={s} section={s} changes={d.changes.filter((c) => c.section === s)} />)
              )}
            </div>
          )}
          {p && (p.state === "imported" || p.state === "superseded") && !d?.problem && (
            <div>
              <p className="muted">
                {p.state === "superseded" ? "Re-activating a previous package is a rollback: approve it again first." : "Review the changes above, then approve."}
              </p>
              <button className="btn primary" disabled={!!busy} onClick={() => act("approve")}>
                {busy === "approve" ? "Approving…" : "Approve"}
              </button>
            </div>
          )}
          {p?.state === "approved" && !d?.problem && (
            <form
              onSubmit={(e) => {
                e.preventDefault();
                act("activate");
              }}
            >
              <p className="muted">
                Activating pushes this package's parameters to the PLC through the command handshake, waits for the PLC to confirm them, then
                switches the HMI over. If the bank arrangement changes, every bank must be in Auto with no route; the PLC then restarts every
                bank with a full purge.
              </p>
              {d?.blocked && <div className="refusal">{d.blocked}</div>}
              <label className="field">
                Your PIN, to confirm
                <input type="password" inputMode="numeric" autoComplete="off" value={pin} onChange={(e) => setPin(e.target.value)} />
              </label>
              <button className="btn primary" type="submit" disabled={!!busy || !pin}>
                {busy === "activate" ? "Activating…" : "Activate"}
              </button>
            </form>
          )}
          {done && <div className="ok-note">{done}</div>}
          {error && (
            <div className="refusal" role="alert">
              {error}
            </div>
          )}
        </div>
      </aside>
    </>
  );
}

function ChangeTable({ section, changes }: { section: string; changes: ConfigChange[] }) {
  return (
    <table className="list changes">
      <thead>
        <tr>
          <th colSpan={3}>{section}</th>
        </tr>
      </thead>
      <tbody>
        {changes.map((c, i) => (
          <tr key={`${c.item}${i}`}>
            <td>{c.item}</td>
            <td className="muted change-from">{c.from || "—"}</td>
            <td className="change-to">{c.to || "—"}</td>
          </tr>
        ))}
      </tbody>
    </table>
  );
}
