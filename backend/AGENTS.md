# Go backend

## Ownership and entry points

- Put Wails bindings, native dialogs, menus and lifecycle hooks in `cmd/labellabs-wails/`. Route desktop calls into `internal/api/*_service.go`. The HTTP handlers also exercise the service in tests.
- The TypeScript in `../src/bindings/` is generated from the exported methods of `Service` in `cmd/labellabs-wails/`. Never edit it by hand. After adding, removing, renaming or changing the signature of a bound method, run `bun run bindings` from the repo root and commit the regenerated files with the Go change. CI regenerates the bindings and fails if the committed copy differs.
- Use `serviceFolder` in `internal/api/folder_service.go` for work against the active folder. Honor its merged cancellation context and defer release so a folder switch cannot redirect pending work into another dataset.
- Put label conversion in `internal/label/`, persistence and recovery in `internal/folder/`, and export selection, split and copy logic in `internal/export/`. Keep preview and export on the same eligibility rules. Export must preserve the source files.
- Use `internal/logging/` for backend diagnostics. Preserve category names shared with the renderer and daily logs in user data.

## Persistence and media

- Preserve byte parity with `testdata/`. Use `label.FixedJS` for YOLO decimals and the folder JSON writer for JS-compatible escaping, indentation and trailing-newline behavior.
- Keep AI metadata out of YOLO text. Version 3 JSON files in `.ll_meta/` match labels by index and geometry fingerprint. Preserve pose keypoint matching and confidence invalidation on geometry edits (`internal/label/meta.go`).
- Keep store mutations and the fsynced journal coordinated. Replay tolerates a torn last record. Return recovery entries for explicit confirmation (`internal/folder/store.go`, `journal.go`).
- Preserve both filename validation and canonical containment checks in `internal/api/media.go`, including checks through symlinks and Windows junctions.
- Use `internal/parallel.Each` for independent per-image I/O. Count completions safely and keep reported progress monotonic. Work already in flight can finish after the first error, so keep batches safe to retry.
- Keep speculative thumbnail warming cancellable, memory-bounded and at background priority on Windows. On-demand batches race warming for the same paths and need unique temporary files. Cache encoded full-image bytes within the LRU limits (`internal/cache/`).

## Inference

- Preserve cgo-free runtime loading and pinned runtime libraries shipped beside the executable (Windows: Windows ML 2.5.96 / ORT 1.28.3 via `scripts/fetch-winml.*`; nothing is `go:embed`ed). Check native signatures in the pinned package's `onnxruntime_c_api.h` before changing version-specific slots. CI verifies the offline member lists in `internal/infer/reference/` against those headers. Windows paths use UTF-16 and Unix paths use UTF-8.
- Hold the non-reentrant manager job gate across batch preparation, queueing and execution. Parallelize preparation and serialize native runs. A prepared tensor belongs to its originating session (`internal/api/ai_service.go`, `internal/infer/manager_windows.go`).
- Keep memory reservations until run or discard. On cancellation stop admitting work, release queued buffers and wait for the in-flight native call (`internal/infer/preparation_budget.go`).
- Windows tiers are `cpu`, `directml` (built in, no download) and `winml` (Windows ML catalog EP, Windows 11 24H2+). There is no CUDA tier and no tier download. Cover each selectable tier in session creation and preserve the winml -> directml -> cpu fallback reporting. `DirectML.dll` and `Microsoft.Windows.AI.MachineLearning.dll` must stay beside `onnxruntime.dll`.
- Windows ML rules: ship all three DLLs together, because Microsoft does not support shipping without `Microsoft.Windows.AI.MachineLearning.dll`. `DirectML.dll` is not a static import of `onnxruntime.dll`, so keep the `SetDllDirectory` or explicit load. Shared Go inference code must stay within `ORT_API_VERSION` 28 (Windows ML ORT 1.28.3), or gate ORT 1.32 features to Linux and macOS. The Windows ML OS floor is Windows 10 1903 (build 18362).

## Focused verification

- From this directory run `go test -count=1 ./e2e/` for the headless service workflow or `go test ./internal/label -run TestGoldenLabelToYoloLine` for serialization parity. Follow the platform-specific full checks in the root guide.
- For memory/performance comparisons use one `cmd/llbench` scenario per process, the same seed and consistent cache conditions. See the runnable sample in the root README. Peak working set is a process-lifetime counter.
