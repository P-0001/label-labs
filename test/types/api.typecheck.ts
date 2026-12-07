import type { Api } from "../../src/api.js";

// Compile-only coverage, run by `bun run typecheck`. Follow every API method's
// inputs and awaited result, including nested DTO fields and event callbacks.
type ContainsAny<T> = 0 extends 1 & T
  ? true
  : T extends (...args: infer Args) => infer Result
    ? true extends ContainsAny<Args> | ContainsAny<Awaited<Result>>
      ? true
      : false
    : T extends readonly (infer Item)[]
      ? ContainsAny<Item>
      : T extends object
        ? true extends { [Key in keyof T]: ContainsAny<T[Key]> }[keyof T]
          ? true
          : false
        : false;

type AssertFalse<T extends false> = T;
export type ApiHasNoAny = AssertFalse<ContainsAny<Api>>;

// These examples also reject unknown fields and wrong field types: replacing
// a response with an untyped map makes the @ts-expect-error directives fail.
export async function checkApiResponses(api: Api) {
  const saved = await api.labels.save("image.jpg", [], 640, 480);
  saved.lines satisfies number;
  saved.ok satisfies boolean;
  // @ts-expect-error Saved line counts are numeric.
  saved.lines satisfies string;

  const opened = await api.app.openDataFolder();
  opened.ok satisfies boolean;
  if (!opened.ok) opened.error satisfies string;
  // @ts-expect-error Unknown response fields must not escape through any.
  opened.notAField.deeply.wrong();

  const installed = await api.ai.installTier("winml");
  installed.tier satisfies string;
  // @ts-expect-error Installed tier identifiers are strings.
  installed.tier satisfies number;

  const selected = await api.ai.selectTier("cpu");
  selected.active_tier satisfies string;
  const removed = await api.ai.uninstallTier("winml");
  removed.active_tier satisfies string;
  // @ts-expect-error Tier selection returns active_tier, not tier.
  void selected.tier;

  const converter = await api.ai.installConverter();
  converter.ok satisfies boolean;
  const uninstalled = await api.ai.uninstallConverter();
  uninstalled.ok satisfies boolean;
  // @ts-expect-error Converter operations only return their success flag.
  void converter.notAField;

  const logged = await api.log.info("APP", "message");
  logged.ok satisfies boolean;
  // @ts-expect-error Logging returns a boolean success flag.
  logged.ok satisfies string;
}
