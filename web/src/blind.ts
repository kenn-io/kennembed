export type Vote = { query: string; winner: 0 | 1 | null; identical: boolean };

export const identical = (a: number[], b: number[]) =>
  a.length === b.length && a.every((hit, i) => hit === b[i]);

export function tally(votes: Vote[]) {
  const wins = [0, 0];
  for (const { winner } of votes) if (winner !== null) wins[winner]++;
  return { wins, ties: votes.length - wins[0] - wins[1] };
}

// One search either way can be luck, so a preference needs a lead of two.
export function preferred(votes: Vote[]): 0 | 1 | null {
  const { wins } = tally(votes);
  if (Math.abs(wins[0] - wins[1]) < 2) return null;
  return wins[0] > wins[1] ? 0 : 1;
}

// Small samples can index in a few hundredths of a second.
export function elapsed(ms: number): string {
  if (ms >= 1000) return `${(ms / 1000).toFixed(1)} seconds`;
  const whole = Math.max(1, Math.round(ms));
  return `${whole} millisecond${whole === 1 ? "" : "s"}`;
}
