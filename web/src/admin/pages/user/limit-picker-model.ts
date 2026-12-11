// What the field "Other" of a limit picker sets: the number typed in it, when it is one the limit takes.

/** The typed text as a whole number from min to max, both included; null when it is none. */
export function typedLimit(typed: string, min: number, max: number): number | null {
  const n = Number(typed);
  return typed.trim() !== "" && Number.isInteger(n) && n >= min && n <= max ? n : null;
}
