import { expect, test } from "bun:test";
import fs from "node:fs";

test("Wails production build embeds the frontend from its Go package", () => {
  const main = fs.readFileSync("backend/cmd/labellabs-wails/main.go", "utf8");
  const frontend = fs.readFileSync("backend/internal/frontend/assets.go", "utf8");
  const build = fs.readFileSync("scripts/build-wails.ps1", "utf8");
  const installer = fs.readFileSync("scripts/build-wails-installer.ps1", "utf8");
  const nsis = fs.readFileSync("build/nsis/labellabs.nsi", "utf8");

  expect(main).toMatch(/frontendassets\.Production\(\)/);
  expect(main).not.toMatch(/go:embed/);
  expect(frontend).toMatch(/\/\/go:embed all:assets/);
  expect(frontend).toMatch(/fs\.Sub\(files, "assets\/app"\)/);
  expect(build).toMatch(/build\\minified\\src/);
  expect(build).toMatch(/internal\\frontend\\assets\\app/);
  expect(installer).not.toMatch(/staging["']?\s*,?\s*["']src|build\\minified\\src/);
  expect(nsis).not.toMatch(/staging\\src/);
});

test("Packaged renderer keeps the hardened CSP", () => {
  const html = fs.readFileSync("src/index.html", "utf8");
  const csp = html.match(/Content-Security-Policy[\s\S]*?content="([^"]+)"/);

  expect(csp).not.toBeNull();
  for (const directive of [
    "object-src 'none'",
    "frame-src 'none'",
    "base-uri 'none'",
    "form-action 'none'",
  ]) {
    expect(csp[1]).toContain(directive);
  }
});

test("Installer registers Start Menu and Add/Remove Programs entries", () => {
  const installer = fs.readFileSync("scripts/build-wails-installer.ps1", "utf8");
  const nsis = fs.readFileSync("build/nsis/labellabs.nsi", "utf8");

  expect(installer).toMatch(/\/DAPPVERSION=\$appVersion/);
  expect(nsis).toMatch(/!ifndef APPVERSION/);
  expect(nsis).toMatch(/CreateShortCut "\$SMPROGRAMS\\Label Labs\.lnk"/);
  expect(nsis).toMatch(/Delete "\$SMPROGRAMS\\Label Labs\.lnk"/);
  expect(nsis).toMatch(/WriteRegStr HKCU "\$\{UNINSTALL_KEY\}" "UninstallString"/);
  expect(nsis).toMatch(/WriteRegStr HKCU "\$\{UNINSTALL_KEY\}" "DisplayVersion"/);
  expect(nsis).toMatch(/DeleteRegKey HKCU "\$\{UNINSTALL_KEY\}"/);
  expect(nsis).toMatch(/Delete "\$INSTDIR\\labellabs-wails\.exe"/);
  expect(nsis).not.toMatch(/RMDir \/r "\$INSTDIR"/);
});

test("Setup and uninstall guard the running app and expose version resources", () => {
  const main = fs.readFileSync("backend/cmd/labellabs-wails/main.go", "utf8");
  const nsis = fs.readFileSync("build/nsis/labellabs.nsi", "utf8");
  const guard = nsis.match(/!macro GuardRunningApp([\s\S]*?)!macroend/)?.[1];

  expect(main).toMatch(/UniqueID: "com\.labellabs\.app"/);
  expect(nsis).toMatch(/!define APP_MUTEX "wails-app-com\.labellabs\.app-sim"/);
  expect(nsis).toMatch(/Function \.onInit\s+!insertmacro GuardRunningApp\s+FunctionEnd/);
  expect(nsis).toMatch(/Function un\.onInit\s+!insertmacro GuardRunningApp\s+FunctionEnd/);
  expect(guard).toMatch(/CreateMutexW/);
  expect(guard).toMatch(/MB_RETRYCANCEL[^\n]*\/SD IDCANCEL IDRETRY retry/);
  expect(guard).toMatch(/CloseHandle\(p r0\)/);
  expect(guard).toMatch(/\$0 == 0[\s\S]*?SetErrorLevel 1\s+Abort/);
  expect(guard).toMatch(/\$1 == 183[\s\S]*?SetErrorLevel 1\s+Abort/);
  expect(guard).toMatch(/retry:\s+System::Call/);

  expect(nsis).toMatch(/VIProductVersion "\$\{APPVERSION_RESOURCE\}"/);
  expect(nsis).toMatch(/VIFileVersion "\$\{APPVERSION_RESOURCE\}"/);
  expect(nsis).toMatch(/!define APPVERSION_RESOURCE "\$\{APPVERSION\}\.0"/);
  for (const key of [
    "ProductName",
    "CompanyName",
    "FileDescription",
    "FileVersion",
    "ProductVersion",
    "LegalCopyright",
  ]) {
    expect(nsis).toMatch(new RegExp(`VIAddVersionKey "${key}"`));
  }
});

test("Default installer embeds the WebView2 bootstrapper and installs it only when missing", () => {
  const installer = fs.readFileSync("scripts/build-wails-installer.ps1", "utf8");
  const nsis = fs.readFileSync("build/nsis/labellabs.nsi", "utf8");

  expect(installer).toMatch(/LinkId=2124703/);
  expect(installer).toMatch(/Get-AuthenticodeSignature/);
  expect(installer).toMatch(/MicrosoftEdgeWebview2Setup\.exe/);
  expect(nsis).toMatch(
    /!ifndef BUNDLE_WEBVIEW2[\s\S]*File "\$\{ROOT\}\\build\\wails\\staging\\MicrosoftEdgeWebview2Setup\.exe"/,
  );
  expect(nsis).toMatch(/EdgeUpdate\\Clients\\\{F3017226-FE2A-4295-8BDF-00C3A9A7E4C5\}/);
  expect(nsis).toMatch(/ReadRegStr \$0 HKLM/);
  expect(nsis).toMatch(/ReadRegStr \$0 HKCU/);
  expect(nsis).toMatch(/"0\.0\.0\.0"/);
  expect(nsis).toMatch(/\/silent \/install/);
  expect(nsis).not.toMatch(/nsExec::\w+\s+'curl/);
  expect(nsis).toMatch(/MessageBox[^\n]*\/SD IDOK/);
});

test("Unix build script stages the frontend, stamps the version and packages per platform", () => {
  const script = fs.readFileSync("scripts/build-unix.sh", "utf8");
  const pkg = JSON.parse(fs.readFileSync("package.json", "utf8"));

  expect(script).toMatch(/bun run minify/);
  expect(script).toMatch(/build\/minified\/src/);
  expect(script).toMatch(/internal\/frontend\/assets\/app/);
  expect(script).toMatch(/trap cleanup EXIT/);
  expect(script).toMatch(/CGO_ENABLED=1/);
  expect(script).toMatch(
    /-ldflags "-s -w -X main\.version=\$version -X main\.releaseRepo=\$release_repo"/,
  );
  expect(script).toMatch(/fetch-ort\.sh/);
  expect(script).toMatch(/Intel Macs are not supported/);
  expect(script).toMatch(/Contents\/Frameworks\/libonnxruntime\.dylib/);
  expect(script).toMatch(/MACOS_SIGN_IDENTITY/);
  expect(script).toMatch(/notarytool submit/);
  expect(script).toMatch(/stapler staple/);
  expect(script).toMatch(/libonnxruntime\.so/);
  expect(pkg.scripts["build:unix"]).toBe("bash scripts/build-unix.sh");
  // NTFS has no exec bit; the Linux and macOS jobs enforce it.
  if (process.platform !== "win32") {
    expect(fs.statSync("scripts/build-unix.sh").mode & 0o111).not.toBe(0);
  }
});

test("macOS bundle metadata matches the app identity", () => {
  const main = fs.readFileSync("backend/cmd/labellabs-wails/main.go", "utf8");
  const plist = fs.readFileSync("build/darwin/Info.plist", "utf8");
  const id = main.match(/UniqueID: "([^"]+)"/)?.[1];

  expect(id).toBe("com.labellabs.app");
  expect(plist).toContain(`<string>${id}</string>`);
  expect(plist).toMatch(/<key>CFBundleExecutable<\/key>\s*<string>label-labs<\/string>/);
  expect(plist).toMatch(/<key>NSHighResolutionCapable<\/key>\s*<true\/>/);
  expect(plist).toContain("@VERSION@");
  expect(fs.statSync("build/darwin/icon.icns").size).toBeGreaterThan(0);
  expect(fs.readFileSync("build/linux/label-labs.desktop", "utf8")).toMatch(/^Icon=label-labs$/m);
});

test("Host uses the OS config directory and keeps macOS app and Edit menus", () => {
  const main = fs.readFileSync("backend/cmd/labellabs-wails/main.go", "utf8");
  const menus = fs.readFileSync("backend/cmd/labellabs-wails/menus.go", "utf8");

  expect(main).toMatch(/os\.UserConfigDir\(\)/);
  expect(main).not.toMatch(/Getenv\("APPDATA"\)/);
  expect(menus).toMatch(/application\.EditMenu/);
  expect(menus).toMatch(/SetAccelerator\("CmdOrCtrl\+Q"\)/);
});

test("CI and release build Linux and macOS with the fetched ONNX Runtime", () => {
  const ci = fs.readFileSync(".github/workflows/ci.yml", "utf8");
  const release = fs.readFileSync(".github/workflows/release.yml", "utf8");

  expect(ci).toMatch(/libgtk-4-dev libwebkitgtk-6\.0-dev/);
  expect(ci).toMatch(/fetch-ort\.sh linux-x64/);
  expect(ci).toMatch(/fetch-ort\.sh osx-arm64/);
  expect(ci).toMatch(/LL_REQUIRE_ORT=1/);
  expect(ci).toMatch(/runs-on: macos-latest/);
  expect(release).toMatch(/ubuntu-24\.04-arm/);
  expect(release).toMatch(/needs: \[windows, offline, linux, macos\]/);
  expect(release).toMatch(/name: dist-macos/);
  expect(release).toMatch(/name: dist-linux-\$\{\{ matrix\.arch \}\}/);
});

test("Update source repo comes from package.json and reaches every build", () => {
  const pkg = JSON.parse(fs.readFileSync("package.json", "utf8"));
  const match = pkg.repository.url.match(
    /github\.com[/:]([A-Za-z0-9._-]+\/[A-Za-z0-9._-]+?)(?:\.git)?\/?$/,
  );
  const main = fs.readFileSync("backend/cmd/labellabs-wails/main.go", "utf8");

  expect(match).not.toBeNull();
  expect(main).toContain(`var releaseRepo = "${match[1]}"`);
  for (const script of ["scripts/build-unix.sh", "scripts/build-wails.ps1"])
    expect(fs.readFileSync(script, "utf8")).toMatch(/-X main\.releaseRepo=/);
});
