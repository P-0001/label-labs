!ifndef ROOT
  !error "ROOT is required"
!endif

# Install paths contain the user name; keep non-ANSI names intact.
Unicode true

!include LogicLib.nsh

# Passed by scripts/build-wails-installer.ps1 from package.json. The fallback
# keeps a manual `makensis` invocation working.
!ifndef APPVERSION
  !define APPVERSION "0.0.0"
!endif

# VERSIONINFO requires four numeric components; APPVERSION stays three-part for display.
# The build script passes it so a prerelease suffix (1.2.3-beta.1) does not break this.
!ifndef APPVERSION_RESOURCE
  !define APPVERSION_RESOURCE "${APPVERSION}.0"
!endif

!define UNINSTALL_KEY "Software\Microsoft\Windows\CurrentVersion\Uninstall\Label Labs"

# Default is zlib; the Electron installer used LZMA, so without this the same
# payload produces a much larger setup.exe.
SetCompressor /SOLID lzma

VIProductVersion "${APPVERSION_RESOURCE}"
VIFileVersion "${APPVERSION_RESOURCE}"
VIAddVersionKey "ProductName" "Label Labs"
VIAddVersionKey "CompanyName" "Label Labs"
VIAddVersionKey "FileDescription" "Label Labs Installer"
VIAddVersionKey "FileVersion" "${APPVERSION}"
VIAddVersionKey "ProductVersion" "${APPVERSION}"
VIAddVersionKey "LegalCopyright" "Copyright (c) Label Labs"

Name "Label Labs"
OutFile "${ROOT}\build\wails\Label-Labs-Setup.exe"
InstallDir "$LOCALAPPDATA\Label Labs"
RequestExecutionLevel user
Icon "${ROOT}\build\icon.ico"
UninstallIcon "${ROOT}\build\icon.ico"
Page directory
Page instfiles
UninstPage uninstConfirm
UninstPage instfiles

# Match the Wails host's SingleInstance UniqueID. Keep the handle open so the
# app cannot start while setup or uninstall is mutating its files.
!define APP_MUTEX "wails-app-com.labellabs.app-sim"
!macro GuardRunningApp
retry:
  System::Call 'kernel32::CreateMutexW(p 0, i 0, w "${APP_MUTEX}") p .r0 ?e'
  Pop $1
  ${If} $0 == 0
    MessageBox MB_OK|MB_ICONSTOP "Label Labs could not check whether the app is running. Close it manually and try again." /SD IDOK
    SetErrorLevel 1
    Abort
  ${EndIf}
  ${If} $1 == 183
    System::Call 'kernel32::CloseHandle(p r0)'
    MessageBox MB_RETRYCANCEL|MB_ICONEXCLAMATION "Close Label Labs before continuing." /SD IDCANCEL IDRETRY retry
    SetErrorLevel 1
    Abort
  ${EndIf}
  # Deliberately retain $0's handle through setup/uninstall; Windows closes it on process exit.
!macroend

Function .onInit
  !insertmacro GuardRunningApp
FunctionEnd

Function un.onInit
  !insertmacro GuardRunningApp
FunctionEnd

!ifndef BUNDLE_WEBVIEW2
# Microsoft's documented check: the runtime is present when the per-machine or the
# per-user client key holds a pv above 0.0.0.0. NSIS is a 32-bit process, so the
# HKLM read lands in WOW6432Node on 64-bit Windows, where the runtime registers;
# HKCU\Software is not redirected.
!define WEBVIEW2_CLIENT_KEY "SOFTWARE\Microsoft\EdgeUpdate\Clients\{F3017226-FE2A-4295-8BDF-00C3A9A7E4C5}"

# Leaves the installed runtime version in $0, or "" when there is none.
Function WebView2Version
  ReadRegStr $0 HKLM "${WEBVIEW2_CLIENT_KEY}" "pv"
  ${If} $0 == ""
  ${OrIf} $0 == "0.0.0.0"
    ReadRegStr $0 HKCU "${WEBVIEW2_CLIENT_KEY}" "pv"
  ${EndIf}
  ${If} $0 == "0.0.0.0"
    StrCpy $0 ""
  ${EndIf}
FunctionEnd

# Evergreen WebView2 ships with Windows 11 and patched Windows 10, so the common
# case installs nothing. Microsoft's ~2 MB bootstrapper is embedded rather than
# fetched with curl.exe, which older or locked-down Windows builds may lack; it
# still downloads the runtime itself, so only setup ever needs the network - the
# app never does. Run unelevated it installs per-user, matching this installer.
Function EnsureWebView2
  Call WebView2Version
  ${If} $0 != ""
    DetailPrint "Microsoft WebView2 runtime $0 is already installed."
    Return
  ${EndIf}

  DetailPrint "Installing the Microsoft WebView2 runtime..."
  InitPluginsDir
  SetOutPath "$PLUGINSDIR"
  File "${ROOT}\build\wails\staging\MicrosoftEdgeWebview2Setup.exe"
  StrCpy $1 "the bootstrapper could not be started"
  ExecWait '"$PLUGINSDIR\MicrosoftEdgeWebview2Setup.exe" /silent /install' $1
  Delete "$PLUGINSDIR\MicrosoftEdgeWebview2Setup.exe"

  # The registry, not the bootstrapper's exit code, decides: a runtime that another
  # process installed concurrently is just as usable as one this run installed.
  Call WebView2Version
  ${If} $0 != ""
    DetailPrint "Installed Microsoft WebView2 runtime $0."
    Return
  ${EndIf}

  DetailPrint "Microsoft WebView2 runtime installation failed (exit code $1)."
  MessageBox MB_OK|MB_ICONEXCLAMATION "Label Labs could not install the Microsoft WebView2 runtime (exit code $1). This step needs an internet connection.$\n$\nInstallation will continue, but the app will not start until you install WebView2 from https://developer.microsoft.com/microsoft-edge/webview2/." /SD IDOK
FunctionEnd
!endif

Section
!ifndef BUNDLE_WEBVIEW2
  # Before SetOutPath "$INSTDIR": EnsureWebView2 moves the output path, and
  # CreateShortCut takes the shortcut's working directory from it.
  Call EnsureWebView2
!endif
  SetOutPath "$INSTDIR"
  File "${ROOT}\build\wails\staging\labellabs-wails.exe"
  # Windows ML runtime: must sit beside the exe (the app loads it from there).
  File "${ROOT}\build\wails\staging\onnxruntime.dll"
  File "${ROOT}\build\wails\staging\DirectML.dll"
  File "${ROOT}\build\wails\staging\Microsoft.Windows.AI.MachineLearning.dll"
  File "${ROOT}\build\wails\staging\license.txt"
  File "${ROOT}\build\wails\staging\ThirdPartyNotices.txt"
!ifdef BUNDLE_CONVERTER
  File "${ROOT}\build\wails\staging\pt-converter.exe"
!endif
!ifdef BUNDLE_WEBVIEW2
  # Offline bundle: the app-owned runtime wins over anything installed system-wide.
  File /r "${ROOT}\build\wails\staging\webview2"
!endif
  WriteUninstaller "$INSTDIR\uninstall.exe"
  CreateShortCut "$DESKTOP\Label Labs.lnk" "$INSTDIR\labellabs-wails.exe" "" "$INSTDIR\labellabs-wails.exe" 0
  CreateShortCut "$SMPROGRAMS\Label Labs.lnk" "$INSTDIR\labellabs-wails.exe" "" "$INSTDIR\labellabs-wails.exe" 0

  # Per-user install, so the uninstall entry is under HKCU. Without it uninstall.exe
  # exists but never appears in Settings > Apps.
  WriteRegStr HKCU "${UNINSTALL_KEY}" "DisplayName" "Label Labs"
  WriteRegStr HKCU "${UNINSTALL_KEY}" "DisplayVersion" "${APPVERSION}"
  WriteRegStr HKCU "${UNINSTALL_KEY}" "Publisher" "Label Labs"
  WriteRegStr HKCU "${UNINSTALL_KEY}" "DisplayIcon" "$INSTDIR\labellabs-wails.exe,0"
  WriteRegStr HKCU "${UNINSTALL_KEY}" "InstallLocation" "$INSTDIR"
  WriteRegStr HKCU "${UNINSTALL_KEY}" "UninstallString" '"$INSTDIR\uninstall.exe"'
  WriteRegStr HKCU "${UNINSTALL_KEY}" "QuietUninstallString" '"$INSTDIR\uninstall.exe" /S'
  WriteRegDWORD HKCU "${UNINSTALL_KEY}" "NoModify" 1
  WriteRegDWORD HKCU "${UNINSTALL_KEY}" "NoRepair" 1
SectionEnd

Section "Uninstall"
  Delete "$DESKTOP\Label Labs.lnk"
  Delete "$SMPROGRAMS\Label Labs.lnk"
  DeleteRegKey HKCU "${UNINSTALL_KEY}"
  # Remove only what setup created. The directory page accepts any folder, so a
  # recursive delete of $INSTDIR could erase unrelated files next to the app.
  Delete "$INSTDIR\labellabs-wails.exe"
  Delete "$INSTDIR\pt-converter.exe"
  Delete "$INSTDIR\onnxruntime.dll"
  Delete "$INSTDIR\DirectML.dll"
  Delete "$INSTDIR\Microsoft.Windows.AI.MachineLearning.dll"
  Delete "$INSTDIR\license.txt"
  Delete "$INSTDIR\ThirdPartyNotices.txt"
  Delete "$INSTDIR\uninstall.exe"
  RMDir /r "$INSTDIR\webview2"
  RMDir "$INSTDIR"
SectionEnd
