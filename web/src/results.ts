// Small samples can index in a few hundredths of a second.
export function elapsed(ms: number): string {
  if (ms === 0) return "0 milliseconds";
  if (ms >= 1000) return `${(ms / 1000).toFixed(1)} seconds`;
  const whole = Math.max(1, Math.round(ms));
  return `${whole} millisecond${whole === 1 ? "" : "s"}`;
}

// Whether no other model returned this document.
export const onlyIn = (hits: number[][], side: number, hit: number) =>
  hits.every((other, i) => i === side || !other.includes(hit));
