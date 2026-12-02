import { Volume2, VolumeX } from "lucide-react";
import { useEffect, useRef, useState } from "react";
import { loudAlarms, silenceKeys, toneFor } from "../lib/sound";
import { useLive, usePlcNow } from "../live/LiveContext";

const PREF = "tbs-sound";

/**
 * The station's audible alarm (PLAN.md §19): a repeating tone while an
 * unacknowledged alarm is loud, two-tone fast for alarms, slow for
 * warnings. Browsers block sound until someone interacts with the page
 * (e.g. after a reboot), so that state is shown plainly and fixed with one
 * click. Silence is local to this station until a new alarm comes in.
 */
export function AlarmSound() {
  const live = useLive();
  const now = usePlcNow() ?? Date.now();
  const [wanted, setWanted] = useState(() => localStorage.getItem(PREF) !== "off");
  const [blocked, setBlocked] = useState(true);
  const [silenced, setSilenced] = useState<Set<string>>(new Set());
  const ctx = useRef<AudioContext | null>(null);

  const loud = loudAlarms(live.alarms, now);
  const tone = live.state?.plc ? toneFor(loud, silenced) : null;

  const unlock = async () => {
    try {
      ctx.current ??= new AudioContext();
      await ctx.current.resume();
      setBlocked(ctx.current.state !== "running");
    } catch {
      setBlocked(true);
    }
  };
  // Try at start (works if the browser allows it); a click unlocks otherwise.
  useEffect(() => {
    if (!wanted) return;
    unlock();
    const onGesture = () => unlock();
    window.addEventListener("pointerdown", onGesture, { once: true });
    return () => window.removeEventListener("pointerdown", onGesture);
  }, [wanted]);

  useEffect(() => {
    if (!wanted || blocked || !tone || !ctx.current) return;
    const ac = ctx.current;
    const beep = (f: number, at: number, len = 0.18) => {
      const o = ac.createOscillator();
      const g = ac.createGain();
      o.frequency.value = f;
      g.gain.setValueAtTime(0.0001, ac.currentTime + at);
      g.gain.exponentialRampToValueAtTime(0.25, ac.currentTime + at + 0.02);
      g.gain.exponentialRampToValueAtTime(0.0001, ac.currentTime + at + len);
      o.connect(g).connect(ac.destination);
      o.start(ac.currentTime + at);
      o.stop(ac.currentTime + at + len + 0.05);
    };
    const play = () => (tone === "critical" ? (beep(988, 0, 0.12), beep(660, 0.15, 0.12), beep(988, 0.3, 0.12), beep(660, 0.45, 0.12)) : tone === "alarm" ? (beep(880, 0), beep(660, 0.25)) : beep(660, 0));
    play();
    const t = setInterval(play, tone === "critical" ? 1000 : tone === "alarm" ? 1500 : 5000);
    return () => clearInterval(t);
  }, [wanted, blocked, tone]);

  const toggle = () => {
    const next = !wanted;
    setWanted(next);
    localStorage.setItem(PREF, next ? "on" : "off");
    if (next) unlock();
  };

  if (!wanted) {
    return (
      <button className="pill" onClick={toggle} title="Alarm sound is off at this station: click to turn it on">
        <VolumeX size={13} /> Sound off
      </button>
    );
  }
  if (blocked) {
    return (
      <button className="pill warn sound-blocked" onClick={unlock} title="The browser is blocking sound until you click (e.g. after a restart)">
        <VolumeX size={13} /> Click to enable alarm sound
      </button>
    );
  }
  if (tone) {
    return (
      <button className={`pill ${tone === "warning" ? "warn" : "bad"}`} onClick={() => setSilenced(silenceKeys(loud))} title="Silence this station until a new alarm comes in (acknowledge to clear it)">
        <Volume2 size={13} /> Silence
      </button>
    );
  }
  return (
    <button className="pill" onClick={toggle} title="Alarm sound is on: click to turn it off at this station">
      <Volume2 size={13} /> Sound on
    </button>
  );
}
