// window.api is assigned by src/api.ts; its type is derived from the adapter.
interface Window {
  api: import("./api.js").Api;
}
