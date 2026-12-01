import { useEffect, useLayoutEffect, useState } from "react";

/** Below this window width, pages stack their columns and scroll normally. */
export const FIT_MIN_WIDTH = 1100;

/**
 * Pass the element (from a callback ref: `const [el, setEl] = useState()`,
 * `ref={setEl}`) so the hooks run once it's mounted.
 *
 * The height an element can take to reach the bottom of the window (less
 * `gap`), or null when the window is too narrow to fit pages to it.
 * Re-measured on resize and whenever the layout above it moves (e.g. a
 * status banner appears).
 */
export function useFitHeight(el: HTMLElement | null, gap = 16, min = 420): number | null {
  const [h, setH] = useState<number | null>(null);
  useLayoutEffect(() => {
    if (!el) return;
    let frame = 0;
    const measure = () => {
      cancelAnimationFrame(frame);
      frame = requestAnimationFrame(() => {
        if (window.innerWidth < FIT_MIN_WIDTH) return setH(null);
        const top = el.getBoundingClientRect().top + window.scrollY;
        setH(Math.max(min, Math.floor(window.innerHeight - top - gap)));
      });
    };
    measure();
    window.addEventListener("resize", measure);
    // Anything above the element changing size shifts it down or up.
    const ro = new ResizeObserver(measure);
    for (let n: Element | null = el; n && n !== document.body; n = n.parentElement) {
      for (let s = n.previousElementSibling; s; s = s.previousElementSibling) ro.observe(s);
    }
    // A banner inserted above later isn't observed yet, but it changes the
    // page's overall height.
    ro.observe(document.body);
    return () => {
      cancelAnimationFrame(frame);
      window.removeEventListener("resize", measure);
      ro.disconnect();
    };
  }, [el, gap, min]);
  return h;
}

/** An element's content size, kept current. */
export function useSize(el: HTMLElement | null): { w: number; h: number } | null {
  const [size, setSize] = useState<{ w: number; h: number } | null>(null);
  useEffect(() => {
    if (!el) return;
    const ro = new ResizeObserver(([e]) => {
      const { width, height } = e.contentRect;
      setSize((s) => (s && Math.round(s.w) === Math.round(width) && Math.round(s.h) === Math.round(height) ? s : { w: width, h: height }));
    });
    ro.observe(el);
    return () => ro.disconnect();
  }, [el]);
  return size;
}
