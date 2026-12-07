// Renderer logging goes to the backend logger, which writes it to
// <userData>/logs/YYYY-MM-DD.log next to the backend's own entries.
type LogLevel = "info" | "warn" | "error" | "debug";

function forward(level: LogLevel) {
  return (category: string, message: string): void => {
    try {
      Promise.resolve(window.api.log[level](category, message)).catch(() => {});
    } catch {
      // Logging must never break the caller.
    }
  };
}

export const rlog = {
  info: forward("info"),
  warn: forward("warn"),
  error: forward("error"),
  debug: forward("debug"),
};

export function errorText(error: unknown): string {
  if (error && typeof error === "object") {
    const stack: unknown = Reflect.get(error, "stack");
    const message: unknown = Reflect.get(error, "message");
    return String(stack || message || error);
  }
  return String(error);
}

// The message of a failure from the Go service or the runtime, when it is a string.
export function errorMessage(error: unknown): string | undefined {
  const message: unknown = error && typeof error === "object" && Reflect.get(error, "message");
  return typeof message === "string" ? message : undefined;
}

// Capture renderer-side errors that would otherwise be silent.
window.addEventListener("error", (e) => {
  rlog.error(
    "RENDERER",
    `Uncaught error: ${e.error ? e.error.stack : e.message} at ${e.filename}:${e.lineno}:${e.colno}`,
  );
});
window.addEventListener("unhandledrejection", (e) => {
  rlog.error("RENDERER", `Unhandled promise rejection: ${errorText(e.reason)}`);
});
