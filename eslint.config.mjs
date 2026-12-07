import js from "@eslint/js";
import { defineConfig, globalIgnores } from "eslint/config";
import globals from "globals";
import tseslint from "typescript-eslint";

export default defineConfig([
  // Wails-generated bindings are regenerated, never edited.
  globalIgnores(["build/", "out/", "dist/", "src/bindings/"]),
  {
    files: ["**/*.{js,mjs}"],
    plugins: { js },
    extends: ["js/recommended"],
    languageOptions: { ecmaVersion: "latest", sourceType: "module" },
    linterOptions: {
      reportUnusedDisableDirectives: "error",
      reportUnusedInlineConfigs: "error",
    },
    rules: {
      // Prefix intentionally unused parameters with an underscore.
      "no-unused-vars": ["error", { argsIgnorePattern: "^_", ignoreRestSiblings: true }],
      eqeqeq: ["error", "always", { null: "ignore" }],
      "no-var": "error",
      "prefer-const": "error",
      "object-shorthand": "error",
      "prefer-template": "error",
      "no-implicit-coercion": ["error", { allow: ["!!"] }],
      "no-useless-rename": "error",
      "no-useless-concat": "error",
      "no-shadow": "error",
      "no-unused-expressions": "error",
      "no-console": "warn",
    },
  },
  {
    // Renderer modules and compile-only contracts: the typescript-eslint recommended
    // set (not type-aware) plus the shared rules above, with the base rules that
    // misreport TS constructs swapped for their @typescript-eslint equivalents.
    files: ["src/**/*.ts", "test/types/**/*.ts"],
    extends: [tseslint.configs.recommended],
    languageOptions: { ecmaVersion: "latest", sourceType: "module" },
    linterOptions: {
      reportUnusedDisableDirectives: "error",
      reportUnusedInlineConfigs: "error",
    },
    rules: {
      "no-unused-vars": "off",
      "@typescript-eslint/no-unused-vars": [
        "error",
        { argsIgnorePattern: "^_", ignoreRestSiblings: true },
      ],
      "no-shadow": "off",
      "@typescript-eslint/no-shadow": "error",
      eqeqeq: ["error", "always", { null: "ignore" }],
      "no-var": "error",
      "prefer-const": "error",
      "object-shorthand": "error",
      "prefer-template": "error",
      "no-implicit-coercion": ["error", { allow: ["!!"] }],
      "no-useless-rename": "error",
      "no-useless-concat": "error",
      "no-unused-expressions": "off",
      "@typescript-eslint/no-unused-expressions": "error",
      "no-console": "warn",
    },
  },
  {
    // The renderer and src/api.js run in WebView2.
    files: ["src/**"],
    languageOptions: { globals: { ...globals.browser, api: "readonly" } },
  },
  {
    // Tests drive the renderer under jsdom from Bun.
    files: ["test/**"],
    languageOptions: { globals: { ...globals.node, ...globals.browser, api: "readonly" } },
  },
  {
    files: ["scripts/**", "*.config.{js,mjs}"],
    languageOptions: { globals: globals.node },
  },
  {
    // Build scripts and tests report to the terminal.
    files: ["scripts/**", "test/**"],
    rules: { "no-console": "off" },
  },
]);
