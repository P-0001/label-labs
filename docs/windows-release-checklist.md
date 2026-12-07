# Windows release-candidate checklist

Run this manual pass against the release-candidate artifacts before tagging a
Windows release. It covers a clean install, an upgrade from the previous
release (v1.0.0, embedded ONNX Runtime 1.20.1), and an uninstall. Sections B
and C run with the app open. The pass condition is that dataset files stay
byte-identical, except for label edits you make on purpose.

Scope: CPU and DirectML only. Catalog execution providers (`NvTensorRtRtx`,
`WinMLEpEnsureReady`, `EPContext`) are out of scope for this pass. See
"Deferred: catalog execution provider checks" at the end of this file. On
Windows 11 24H2, the Settings GPU list shows a "Windows ML" row. Do not click
"Set up" on that row during this pass. It is out of scope, and it downloads an
execution provider from the Microsoft Store.

## Facts the steps rely on

- The 1.1.0 runtime is ONNX Runtime 1.28.3 from the Windows ML 2.5.96 NuGet
  package. The install folder holds `onnxruntime.dll`, `DirectML.dll` and
  `Microsoft.Windows.AI.MachineLearning.dll` beside the exe.
- Per-user install to `%LOCALAPPDATA%\Label Labs` with no elevation
  (`build/nsis/labellabs.nsi`, `InstallDir`, `RequestExecutionLevel user`).
- The installer and the uninstaller hold the app's single-instance mutex
  `wails-app-com.labellabs.app-sim`. If the app is running, they show "Close
  Label Labs before continuing." with Retry and Cancel. If the running check
  fails, the installer shows "Label Labs could not check whether the app is
  running. Close it manually and try again." A silent `/S` run cancels and
  exits with errorlevel 1.
- The installer never runs the old uninstaller. It overwrites files in place,
  so files that are not in the current install list stay behind.
- The uninstaller deletes only the files it installed, then `webview2\`, then
  the install folder if it is empty. It never touches `%AppData%\Label Labs`.
- App data lives in `%AppData%\Label Labs`: `settings.json`, `logs\`,
  `journal\`, `cache\`, `models\`, `runtime\`, `runtime\active-tier`,
  `runtime\epcontext\`, and the `webview2\` profile.
- Datasets are folders the user picks. Labels are written into the dataset.
  For an image `photo.jpg`, the label is `photo.txt`. The `.txt` file replaces
  the image extension. The dataset also holds `classes.json`,
  `.ll_meta\<stem>.json` and `.ll_recovery\`. The `.ll_recovery\` folder
  appears only after a class is deleted.
- On every start, the new build deletes the v1.0.0 add-ons under
  `%AppData%\Label Labs\runtime`: `cuda-1.20.1\`, `directml-1.20.1\`,
  `onnxruntime-1.20.1.dll` and `*.partial` (`gpu.Addons.CleanupLegacy`). The
  cleanup runs on each start, and it is safe to repeat. A persisted `cuda`
  tier is read back as `directml`.

## Preparation

1. Use the Windows 11 24H2 machine with the RTX 30xx GPU. Note the Windows
   build, the GPU driver version, and whether WebView2 is installed.
2. Download the release-candidate artifacts and check them against
   `SHA256SUMS.txt`. The artifacts are:
   - `Label-Labs-Setup-1.1.0.exe` (online installer)
   - `Label-Labs-Setup-1.1.0-offline.exe` (offline installer)
   - `Label-Labs-1.1.0-portable.zip`
   - `Label-Labs-1.1.0-offline-portable.zip`

   Also download the v1.0.0 installer.
3. Make a test dataset with at least 20 images, existing labels and a
   `classes.json`. Keep a pristine copy elsewhere. Record its hashes:

   ```powershell
   $ds = 'C:\ll-test\dataset'
   Get-ChildItem -Recurse -File $ds | Get-FileHash |
     Select-Object Path, Hash | Export-Csv C:\ll-test\before.csv -NoTypeInformation
   ```

   To compare after a step (an empty result means unchanged):

   ```powershell
   $now = Get-ChildItem -Recurse -File $ds | Get-FileHash | Select-Object Path, Hash
   Compare-Object (Import-Csv C:\ll-test\before.csv) $now -Property Path, Hash
   ```

   Labeling the dataset during a step changes `.txt` files on purpose. In that
   case, record a new baseline after you label and before you run the next
   installer step.
4. Have a YOLO `.onnx` or `.pt` model and one reference image ready. If the
   model is `.pt`, the online build downloads a one-time converter to
   `%AppData%\Label Labs\runtime\pt-converter.exe` on first load. Record that
   download.
5. Note whether setup shows "Installing the Microsoft WebView2 runtime...".
   That line appears only when WebView2 is missing, and it needs internet.
   Record whether it appears.

## A. Clean install

1. Confirm that `%LOCALAPPDATA%\Label Labs`, `%AppData%\Label Labs` and the
   `HKCU\Software\Microsoft\Windows\CurrentVersion\Uninstall\Label Labs` key do
   not exist.
2. Run `Label-Labs-Setup-1.1.0.exe`. This is the online installer.
3. Check the install folder. It must hold exactly these seven files:
   `labellabs-wails.exe`, `onnxruntime.dll`, `DirectML.dll`,
   `Microsoft.Windows.AI.MachineLearning.dll`, `license.txt`,
   `ThirdPartyNotices.txt` and `uninstall.exe`.
4. Check that the Desktop and Start Menu shortcuts exist. Check that
   `DisplayVersion` in the uninstall key is `1.1.0`.
5. Launch the app, open the dataset, and load the model.
6. Run inference on the CPU tier. A fresh install starts on the CPU tier. The
   "Recommended" badge on DirectML does not mean it is active. Note the
   detection count and boxes for the reference image.
7. In Settings, click "Use" on the DirectML row. Switching tier unloads the
   model, so load the model again before running inference. Run the same image
   again.
   - Pass when Settings shows the device as `DIRECTML` with no `(fallback: ...)`
     suffix.
   - Pass when today's log, `%AppData%\Label Labs\logs\YYYY-MM-DD.log`, has no
     `[WARN] [AI] tier directml unavailable` line after the switch. A
     successful DirectML load logs nothing. Only a fallback is logged.
   - Confirm that Task Manager shows GPU activity.
8. Compare the results. CPU and DirectML must agree on the detection count and
   classes. Boxes must match closely.
9. Close the app. Compare the dataset hashes. Only label files you edited on
   purpose may differ.
10. To test the offline installer, uninstall and delete the app folders as in
    section B, step 1. Then repeat sections A.1 to A.9 with
    `Label-Labs-Setup-1.1.0-offline.exe`. The offline installer also installs
    `pt-converter.exe` and a `webview2\` folder. Record those files.

## B. Upgrade from v1.0.0 (app running)

1. Remove the previous install. v1.0.0 has no Apps entry, no uninstall
   registry key and no Start Menu shortcut. To remove v1.0.0, run
   `%LOCALAPPDATA%\Label Labs\uninstall.exe`. It deletes the whole install
   folder. To remove a 1.1.0 build, use Settings > Apps. Then delete
   `%LOCALAPPDATA%\Label Labs` and `%AppData%\Label Labs`.
2. Install v1.0.0. Open the dataset and select the GPU tier. If the GPU tier
   prompts for the CUDA or DirectML download, let it finish. Optionally enable
   launch at login.
3. List the contents of `%AppData%\Label Labs\runtime` and save the list. Expect
   `cuda-1.20.1\` and/or `directml-1.20.1\` (whichever v1.0.0 downloaded),
   `onnxruntime-1.20.1.dll`, `active-tier`, and possibly `*.partial`. Record a
   new dataset baseline.
4. Leave v1.0.0 running and start the release-candidate installer.
   - Expect "Close Label Labs before continuing.".
   - Click Retry with the app still open. The prompt must appear again.
   - Close the app and click Retry. Setup must continue.
5. After setup, list the install folder. Record any files that are not in the
   list from section A, step 3. These are stale files from v1.0.0. They may
   include `pt-converter.exe` and `webview2\`. These are expected leftovers.
   Record them.
6. Launch the new build.
   - Settings must be preserved.
   - The tier must be DirectML, or CPU if CPU was selected before. A saved
     `cuda` tier shows as DirectML.
   - `cuda-1.20.1\`, `directml-1.20.1\` and `onnxruntime-1.20.1.dll` must be
     gone from `runtime\`.
   - `runtime\active-tier` must remain.
7. Run inference on CPU and on DirectML, as in section A, steps 6 to 8.
8. Close the app and compare the dataset hashes.
9. Repeat steps 4 to 8 with a reinstall of the release candidate over itself.
   Leave the previous build running.

## C. Uninstall (app running)

1. Start the app. In Windows Settings > Apps, run the Label Labs uninstaller.
   - Expect the close-the-app prompt. Click Cancel. Nothing may be removed.
2. With the app still running, run the silent uninstaller in place. Do not add
   quotes around the `_?=` path. NSIS requires `_?=` to be last and unquoted,
   even when the path has spaces. Without `_?=`, NSIS relaunches itself from a
   temporary copy and the exit code is lost.

   ```powershell
   $dir = "$env:LOCALAPPDATA\Label Labs"
   Start-Process "$dir\uninstall.exe" -ArgumentList '/S', "_?=$dir" -Wait -PassThru |
     Select-Object ExitCode
   ```

   - Expect exit code 1 and no files removed.
3. Close the app and uninstall normally.
   - The install folder must be gone. If it still exists, it may hold only
     files that the uninstaller did not install. List them.
   - The shortcuts and the uninstall key must be gone.
   - `%AppData%\Label Labs` stays. This is expected.
   - Check `HKCU\Software\Microsoft\Windows\CurrentVersion\Run`. Wails writes a
     value named `label-labs` with data
     `"<install dir>\labellabs-wails.exe" --minimized`. The uninstaller does
     not remove it. If the value is present after uninstall, record it as a
     known leftover.
4. Compare the dataset hashes.

## D. Portable ZIP

1. Extract `Label-Labs-1.1.0-portable.zip` into a fresh folder. It holds six
   files: `labellabs-wails.exe`, the three Windows ML DLLs, `license.txt` and
   `ThirdPartyNotices.txt`. It has no `webview2\` folder, so this machine must
   have WebView2 installed.
2. Run inference on CPU and on DirectML, as in section A, steps 6 to 8.
3. Start the installed app while the portable exe is running. Expect a single
   instance, because both use the same mutex.
4. Compare the dataset hashes.
5. Repeat section D with `Label-Labs-1.1.0-offline-portable.zip`. It also holds
   `pt-converter.exe` and `webview2\`.

## Record

For each section, record pass or fail. Also record the Windows build, the GPU
driver version, and the log lines that show which provider was selected. List
any stale files and leftover registry values. A failure in section A, B, C or D
is a release blocker.

After the pass succeeds, tag `v1.1.0`. The release workflow rejects a tag that
does not match the `package.json` version.

## Deferred: catalog execution provider checks

Not required for 1.1.0. Catalog execution providers need Windows 11 24H2
(build 26100) or later. Windows ML acquires them from the Microsoft Store. The
flow is `WinMLEpCatalogCreate`, `WinMLEpCatalogFindProvider`,
`WinMLEpEnsureReady`, `WinMLEpGetLibraryPath`,
`RegisterExecutionProviderLibrary`, `GetEpDevices`, and then
`SessionOptionsAppendExecutionProvider_V2`. The code is in
`backend/internal/infer/winml_windows.go`, `ort_windows.go`,
`epcontext_cache.go` and `manager_windows.go`.

These checks still require Windows hardware to validate empirically:

- End-to-end `WinMLEpEnsureReady` Store acquisition and Dynamic Dependency
  activation from the unpackaged Go process on Windows 11 24H2+ (including
  offline, Store-blocked and pending-reboot failure modes).
- `NvTensorRtRtx` inference behavior on RTX 30xx+ hardware: cold-start model
  compilation latency, dynamic input shape handling, VRAM footprint,
  `EPContext` caching, and output parity against DirectML and CPU.
- Confirming the `WinMLEpCatalog*` calls and `OrtApi` slots 301 to 305 work
  against the real 2.5.96 DLLs through Go `syscall`. The slot indexes are
  checked against the pinned header by `ort_windows_api_test.go`.
- Confirming that an EP made Ready stays usable after its catalog is released.
  The `WinMLEpInfo` x64 layout (48 bytes, `readyState` at offset 40) is
  checked at compile time with mingw against the pinned header.
- Confirming a `NotReady` EP (installed, but not yet in the process) becomes
  Ready through `WinMLEpEnsureReady` without a download. `Manager.Load` relies
  on this after every app restart.
- Confirming `EPContext` caching on real providers. The cache is implemented
  in `epcontext_cache.go`, in `<userData>/runtime/epcontext/`, with
  `ep.context_embed_mode=1`. Still to check: that `NvTensorRtRtx` produces a
  context model, that the generated model keeps the `names` metadata
  (`meta.json` is the fallback), and how much the cache cuts cold-start time.
