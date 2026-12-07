// localStorage holds UI conveniences only (session, recent folders and
// models), so a full or disabled store degrades to "nothing remembered".

// Stored values may be malformed or from an older version, so the result is
// unknown unless the caller passes a guard; a value failing the guard falls
// back too.
export function readStored<T>(key: string, fallback: T, guard: (value: unknown) => value is T): T;
export function readStored(key: string, fallback: unknown): unknown;
export function readStored(
  key: string,
  fallback: unknown,
  guard?: (value: unknown) => boolean,
): unknown {
  try {
    const raw = window.localStorage.getItem(key);
    if (raw === null) return fallback;
    const value: unknown = JSON.parse(raw) ?? fallback;
    return guard && !guard(value) ? fallback : value;
  } catch {
    return fallback;
  }
}

export function writeStored(key: string, value: unknown): void {
  try {
    window.localStorage.setItem(key, JSON.stringify(value));
  } catch {
    // Not worth surfacing.
  }
}

export function removeStored(key: string): void {
  try {
    window.localStorage.removeItem(key);
  } catch {
    // Not worth surfacing.
  }
}
