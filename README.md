<p align="center">
  <img src="build/icon.svg" alt="Label Labs logo" width="128" height="128">
</p>

# Label Labs

Label Labs is a plug-and-play desktop app for labeling image datasets. Draw bounding boxes and pose keypoints by hand, run a YOLO model to auto-label a single image or a whole folder, and export a YOLO training dataset.

YOLO models in ONNX format run on CPU out of the box with no Python setup. On Windows with a DirectX 12 GPU, enable acceleration in one click by choosing **Use** next to **DirectML** under **Settings > AI acceleration**. Labeling, export, and local ONNX inference work offline on Windows x64, Linux x64 and arm64, and macOS on Apple Silicon.

[Download the Windows installer or portable ZIP, or the Linux or macOS archive, from the latest release.](https://github.com/P-0001/label-labs/releases/latest) To see whether a newer version exists, use **Check for updates** in Settings.

<p align="center">
  <img src="docs/site/images/app-overview.png" alt="Label Labs with a folder open, showing the image list, the canvas with boxes, and the class list">
</p>

New to Label Labs? Read the [online documentation](https://label-labs.mintlify.app/), starting with the [install guide](https://label-labs.mintlify.app/install) and [quickstart](https://label-labs.mintlify.app/quickstart).

## Key features

- Draw, resize, and undo labels on a zoomable canvas. Carry labels forward when labeling consecutive frames.
- Manage class names and colors across a folder. When deleting a class, choose whether to renumber the remaining class IDs in label files.
- Auto-label one image or a batch with a YOLO model. Map model classes to dataset classes and adjust the confidence threshold. CPU inference works on every platform. Windows ships Windows ML 2.5.96 (ONNX Runtime 1.28.3) beside the exe, with DirectML built in; on Windows 11 24H2+ optional Windows ML hardware providers (NVIDIA TensorRT RTX, AMD, Intel OpenVINO, Qualcomm QNN) install from the Microsoft Store. Linux and macOS ship ONNX Runtime 1.32.0 beside the app. Windows x64, Linux x64 and Apple Silicon Macs also support local conversion of trusted PyTorch `.pt` checkpoints.
- Save labels alongside source images as YOLO text. A crash journal lets you review whether to restore changes after an interrupted session.
- Preview a reproducible train/validation/test split and export original, JPEG, or PNG images with matching labels.

## Architecture

The Wails v3 host runs one Go service in the desktop process. The TypeScript renderer uses generated bindings for operations such as saving labels and requesting thumbnails. The canvas loads full images through the host's asset handler.

```mermaid
flowchart LR
    UI["Web view · DOM and canvas"] -->|window.api| W["Wails service bindings"]
    W --> S["Go API"]
    S --> F["Folder store and crash journal"]
    S --> I["ONNX inference"]
    S --> E["Dataset export"]
    UI -->|"/img/…"| A["Wails asset handler"]
    A --> C["Image cache"]
    S -->|progress events via host| UI
```

```text
src/                         TypeScript renderer, HTML, and CSS
  app.ts                     Renderer entry point
  api.ts, bindings/          Wails adapter and generated TypeScript bindings
  canvas/, labels/, images/  Drawing, editing, and navigation
backend/
  cmd/labellabs-wails/       Desktop host, native dialogs, service and asset handlers
  cmd/llbench/               Synthetic dataset and performance measurement CLI
  internal/                  Go API, folder store, cache, export, inference, and settings
  e2e/                       End-to-end tests against the in-process service
test/                        Renderer and adapter contract tests
build/, scripts/             Wails configuration, bundling, and Windows packaging
docs/site/                   User and developer guides
```

## Prerequisites and installation

Supported desktop platforms are **Windows x64**, **Linux x64 and arm64**, and **macOS on Apple Silicon** (arm64). Intel Macs are not supported because ONNX Runtime 1.32 has no Intel macOS build. Install Git, Bun 1.4.2, and Go 1.26.5 on every platform, then the platform's GUI dependencies:

- **Windows:** the Microsoft Edge WebView2 Runtime. Windows builds use Windows PowerShell 5.1.
- **Linux:** GTK 4 and WebKitGTK 6.0 development packages, plus `pkg-config`. On Debian or Ubuntu 24.04, `sudo apt-get install libgtk-4-dev libwebkitgtk-6.0-dev pkg-config`.
- **macOS:** Xcode Command Line Tools, for the C toolchain that the Unix GUI build uses.

### Windows

Install the Wails CLI version pinned in [the Go module](backend/go.mod) and make its executable directory available in your PowerShell session.

```powershell
git clone https://github.com/P-0001/label-labs.git
cd label-labs
go install github.com/wailsapp/wails/v3/cmd/wails3@v3.1.0
$goBin = go env GOBIN
if (-not $goBin) { $goBin = Join-Path (go env GOPATH) 'bin' }
$env:Path += ";$goBin"
bun install --frozen-lockfile
bun run dev
```

The dev host opens with DevTools. Edits to `src/` rebuild the renderer bundle. Press **Ctrl+R** in the window to load it.

| Windows build command                   | Result                                                                                                 |
| --------------------------------------- | ------------------------------------------------------------------------------------------------------ |
| `bun run build:wails`                   | Builds `build/wails/labellabs-wails.exe` (renderer embedded) and stages the Windows ML DLLs beside it. |
| `bun run start`                         | Builds and launches the production executable.                                                         |
| `bun run build:wails-installer`         | Creates an NSIS installer that installs WebView2 during setup if needed.                               |
| `bun run build:wails-installer-offline` | Bundles a fixed WebView2 runtime and the verified PyTorch converter for offline setup.                 |

Both installer builds require NSIS (`makensis.exe`) and write `build/wails/Label-Labs-Setup.exe`. For the offline build, stage the fixed WebView2 runtime under `build/webview2/` first. The build downloads the converter if a verified copy is missing. Both installers and `build/wails/` carry the Windows ML DLLs beside the exe.

### Linux and macOS

`scripts/build-unix.sh` builds the host with cgo enabled, fetches the pinned ONNX Runtime 1.32.0 library, and packages the app. It detects the platform, or accepts `--platform linux-x64`, `linux-arm64`, or `osx-arm64`. It does not use the Wails CLI.

```sh
bun install --frozen-lockfile
bun run build:unix                              # add -- --dry-run to print the plan only
```

| Platform           | Output                                                                |
| ------------------ | --------------------------------------------------------------------- |
| Linux x64 or arm64 | `dist/Label-Labs-<version>-linux-x64.tar.gz` or `-linux-arm64.tar.gz` |
| macOS arm64        | `dist/Label Labs.app` and `dist/Label-Labs-<version>-macos-arm64.zip` |

The macOS app is ad-hoc signed unless `MACOS_SIGN_IDENTITY` is set. It is notarized when `APPLE_ID`, `APPLE_TEAM_ID`, and `APPLE_APP_PASSWORD` are also set. The Linux tarball includes `install.sh` for a per-user install.

On Linux and macOS a **File** and **Help** menu bar is present, and macOS also has the standard app menu (Cmd+Q, Hide) and Edit menu. Windows has no menu bar; use the toolbar buttons and in-app shortcuts.

## Configuration

The host stores its logs, caches, crash journal, models, and settings under the user config directory:

- Windows: `%AppData%\Label Labs`
- macOS: `~/Library/Application Support/Label Labs`
- Linux: `$XDG_CONFIG_HOME/Label Labs`, or `~/.config/Label Labs` when `XDG_CONFIG_HOME` is unset

Change resource limits in **Settings**. The app persists them in the `resources` object of `settings.json` and uses defaults when the file is absent.

| Setting                   | Default | Meaning                                                                                                                                                      |
| ------------------------- | ------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------ |
| `resources.cpuWorkers`    | `0`     | Automatic worker count, capped at 8. Set 1 through the logical CPU count to override.                                                                        |
| `resources.memoryLimitMB` | `0`     | No configured limit. Values from 512 to 1048576 set a soft Go heap limit and constrain thumbnail warm-up. Native inference memory is outside the heap limit. |
| `resources.gpuDevice`     | `0`     | Windows only. GPU adapter index, from 0 to 15, for GPU inference.                                                                                            |

## Usage

1. Open an image folder with the **Open folder** button or drop the folder onto the app. On Linux and macOS, **Ctrl+O** (Cmd+O on macOS) also works. It is a File menu accelerator, and Windows has no menu bar.
2. Create a class and select it. Press **B** and drag a bounding box, or press **P** to draw a pose box and place its keypoints. Press **Enter** to finish the pose.
3. Move between images with the arrow keys. Edits save automatically. For example, a box centered in `frame.jpg` that spans half the image width and a quarter of its height can be represented in `frame.txt` as follows.

   ```text
   0 0.500000 0.500000 0.500000 0.250000
   ```

   The fields are class ID, center X, center Y, width, and height. Coordinates are normalized to image dimensions. Pose rows append X, Y, and visibility for each keypoint. Label Labs stores additional metadata such as AI confidence under `.ll_meta/`.

4. To generate predictions, open **Auto-label**, load a model, map its classes, and choose the current image or a batch. Review the resulting labels on the canvas.
5. Open **Export**, choose the image range and output folder, and review the split preview. The default copies original images, reserves 10% for validation, and uses seed 42. Labeled and viewed images are included by default. Untouched images can be included as background. The output contains `data.yaml` and matching `images/` and `labels/` split directories.

See the [quickstart](https://label-labs.mintlify.app/quickstart), [AI auto-labeling](https://label-labs.mintlify.app/ai-auto-labeling), [export guide](https://label-labs.mintlify.app/export), [label format](https://label-labs.mintlify.app/label-format), [AI inference](https://label-labs.mintlify.app/ai-inference), and [dataset export](https://label-labs.mintlify.app/dataset-export) for details.

## Development and testing

### Branches and releases

| Branch    | Use                                                                  |
| --------- | -------------------------------------------------------------------- |
| `master`  | Stable releases ready for users.                                     |
| `develop` | Bug fixes and small, backward-compatible updates.                    |
| `preview` | Beta work, large features, and changes that may break compatibility. |

Open routine pull requests against `develop` and experimental ones against `preview`. Promote vetted work to `master` through a release pull request. Bring stable fixes back into `develop` and `preview` so both branches stay current.

CI runs on pull requests and on pushes to all three branches. GitHub requires the Linux, macOS, and Windows checks to pass before merging into `master`.

For a public release, tag a commit on `master` with a version such as `v1.2.0`. For a beta, tag a commit on `preview` with a prerelease version such as `v2.0.0-beta.1`. The tag must match `package.json`, prefixed with `v`. GitHub lists beta builds as prereleases, and **Check for updates** uses the latest stable release.

### Local checks

Run these checks from the repository root after installing dependencies.

With [Gitleaks](https://github.com/gitleaks/gitleaks) on your PATH, run `gitleaks git --redact=100 --log-opts="--all" .` to scan local Git history. Use `gitleaks git --redact=100 --staged .` to check staged changes before committing.

```sh
bun run typecheck
bun run lint
bun run format:check
bun run minify
```

On Windows, `bun run test` runs the Bun suite and Go vet/tests, including the desktop host. For the headless end-to-end suite alone, run `bun run test:go:e2e`. After changing a bound Go service method, regenerate its TypeScript bindings with `bun run bindings`.

On Linux, use the headless checks from [CI](.github/workflows/ci.yml). The desktop host is included when the GTK 4 and WebKitGTK 6.0 development packages are installed. Without them, exclude `cmd/labellabs-wails` as shown below.

```bash
bun install --frozen-lockfile
bun run test:web
cd backend
pkgs=$(go list ./... | grep -v cmd/labellabs-wails)
go vet $pkgs
go test $pkgs
```

Windows builds fetch the pinned Windows ML 2.5.96 natives (`onnxruntime.dll`, `DirectML.dll`, `Microsoft.Windows.AI.MachineLearning.dll`) with `scripts/fetch-winml.ps1`; `scripts/fetch-winml.sh build/winml/win-x64` does the same on any host. Point `LL_ORT_LIBRARY` at the fetched `onnxruntime.dll` for real-runtime tests. The OS floor is Windows 10 1903 (build 18362).

To run the ONNX Runtime tests on Linux, fetch the pinned library and point the loader at it. Without `LL_ORT_LIBRARY`, those tests are skipped locally. CI sets `LL_REQUIRE_ORT=1`, which makes a missing library a failure.

```bash
scripts/fetch-ort.sh linux-x64 build/ort/linux-x64
export LL_ORT_LIBRARY="$PWD/build/ort/linux-x64/libonnxruntime.so"
```

### Exercise folder opening without the GUI

From the repository root on Linux, generate a small labeled sample outside the checkout and measure the same folder-open operation the desktop host uses. The JSON report includes duration and peak memory usage.

```bash
cd backend
sample=$(mktemp -d)
go run ./cmd/llbench gen -out "$sample" -count 8 -width 320 -height 240
go run ./cmd/llbench bench -folder "$sample" -scenario open -json
```

## License

Label Labs is licensed under the [MIT License](LICENSE). Third-party components retain their respective licenses.
