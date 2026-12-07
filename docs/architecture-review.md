# Architecture review: deepening opportunities

A read-only review of the Go backend and the TypeScript renderer, looking for places where a module
is shallower than it should be and where moving a seam would make future changes cheaper.

No code was changed for this review. Everything below is either a verified observation or a proposal
awaiting a decision.

Vocabulary is the deep-module one: **module** (anything with an interface and an implementation),
**interface** (everything a caller must know — signature, invariants, ordering, error modes),
**depth** (behaviour per unit of interface), **seam** (where an interface lives), **adapter** (a
concrete thing filling a seam), **leverage** (what callers get) and **locality** (what maintainers
get). Domain nouns come from [GLOSSARY.md](../GLOSSARY.md).

## Method

Both trees were read directly, plus two read-only delegated passes (one over `internal/infer` and
its consumers, one over `internal/folder`, `internal/cache` and `internal/api`). Every claim that
became a candidate was re-checked against the source: diffs, line overlaps, call counts, test
coverage and the exact `file:line` for each.

Not verified: `ort_windows.go`'s session-opening body (936 lines of ORT FFI — its per-OS split is
justified), `ort_unix_api.go`'s index tables, and runtime behaviour of anything (nothing was built
or run).

## The shape of the problem

Two different failures, one in each half of the codebase.

**Backend.** The domain logic is mostly deep and well-owned — `internal/label` is pure and golden-
tested, `folder.Store` owns its directory behind one mutex, `export` shares its eligibility rules
between preview and run. The failures are at the *edges*: the **folder session** lives inside the
HTTP transport file, the inference platform seam is a whole-file copy, and the typed-service seam
stops at `map[string]any` for more than half of its methods.

**Renderer.** There is no framework and no dependency injection, so every feature module imports
`state` and every other feature it needs. Nine modules form one strongly-connected component, and
the "function declarations survive import cycles" rule in `AGENTS.md` is a workaround for that shape
rather than a style preference. The one module that gets it right is `src/api.ts`: tiny interface
(`window.api.*`), large implementation (timing, the drop-path handshake, event subscriptions), and
nothing outside it touches the bindings.

---

## Candidates

Ordered by how much future change each would make cheaper, not by size.

### 01 — The folder session lives in the HTTP transport file

**Verdict:** viable, cheap, do early.

**Evidence.** `backend/internal/api/folder.go` opens with `// HTTP endpoints for folder/label state`
and then spends its first 249 lines on the **folder session**: admission refcounts
(`folderLease`), generation numbers, retirement that waits for in-flight work, the journal-path hash
and the same-folder comparison. The typed service (`folder_service.go:56-85`) imports that
lifecycle from the transport file, and `server.go:45,71,85-86` builds and wires it. Four other files
reach it through `requireFolder(w http.ResponseWriter)` (`folder.go:284`).

**Why it costs.** The dependency runs transport → service → store, but the transport is upstream of
the service. Tracing one `OpenFolder` means hopping `folder_service.go` → `folder.go` (named after a
transport) → `folder/store.go`. A change to session lifecycle lands in a file whose name says HTTP.

**Proposed change.** Move `folderGeneration`, `folderLease`, `FolderState` and `openLease` into a
file that names them, or into `internal/folder` next to `Store`, which already owns the journal and
the directory. Leave `folder.go` holding only `decodeBody`, `writeJSON` and handlers.

**Deletion test.** Deleting the HTTP handlers would not make this complexity vanish — it would have
nowhere to live. The session earns its keep; the defect is placement, so this is a seam move, not a
rewrite.

**Test surface.** `service_lifecycle_test.go` and `lifetime_limits_test.go` currently build a
`Server` and an `http.ServeMux` to exercise session lifecycle. After the move they can drive the
session directly.

---

### 02 — 17 of 31 Service methods return untyped results

**Verdict:** viable, highest leverage per line changed.

**Evidence.** `backend/cmd/labellabs-wails/service.go` has 31 bound methods; **17** return a
`map[string]any`, `map[string]bool`, `map[string]int` or bare `any`. The generated bindings
therefore type them `{ [_ in string]?: any }`, and the renderer patches the hole with
`callAs<T>()` — **15 call sites** in `src/api.ts:86-90` — plus **31 interfaces** in
`src/core/types.ts`, of which ~150 lines duplicate result shapes Go declined to declare. A
compile-only test (`test/types/api.typecheck.ts`, 60 lines) exists to pin those casts, and it
asserts the *cast*, not the Go side.

**Why it costs.** The failure mode is silent drift: change a result key in Go and nothing in
TypeScript fails. The same seam also loses tier identity — `gpu.Tier` is a typed string in Go but
`string` in the renderer, so `"winml"` is spelled out in `settings/panel.ts:12-31`,
`ai/autolabel.ts:52,60,69` and `manager_windows.go`.

**Proposed change.** Declare a result struct per method, as the codebase already does for
`FolderOpenResult`, `AIStatusResult`, `AIPredictResult`, `LabelResult` and `BatchLabelResult`.
Regenerate the bindings (`bun run bindings`), then delete `callAs` and the duplicate interfaces.

**Deletion test.** Delete `callAs` and `core/types.ts`'s result shapes — the complexity does not
reappear anywhere, because the generator produces it. That is the signal the layer is pure
pass-through.

**Risk.** Touches 17 signatures plus the generated bindings, which CI checks for staleness. Medium
blast radius, low conceptual risk.

---

### 03 — The inference platform seam is a whole-file copy

**Verdict:** viable, recommended first. **Proposed, not yet agreed** — see the open questions at the
end.

**Evidence.**

- `predict_unix.go` and `predict_windows.go` differ by exactly one thing: the build tag. 103 lines
  vs 101, `diff` output is `1,2d0 < //go:build linux || darwin`.
- The manager pair shares **25 of its functions** (26 on unix, 27 on Windows). 318 of
  `manager_unix.go`'s 355 lines also appear verbatim in `manager_windows.go` — counting blank lines
  and braces, so treat it as an upper bound on the shared code, not an exact figure. Only three
  functions are platform-exclusive: `(*Manager).runtimeLibrary` (unix), `fallbackChain` and
  `(*Manager).epContextRoot` (windows). The two `Manager` structs differ by one field: Windows'
  `prepare prepareFlight`.
- Drift is already visible: unix `Load` guards `.pt` conversion with `pt_unsupported_platform`
  (`manager_unix.go:69-73`); Windows has no equivalent because its `converterAvailable` is a
  constant.
- Inference is the hottest area in the repo — infer files appear in most of the last 25 commits — so
  every fix there is currently written twice.

**Why it costs.** Locality, purely. A decode, a clamp, a cancellation check or an error string has
two homes that can and do diverge, and adding a tier or a platform means re-reading 800 lines to
find the four that differ.

**Proposed change.** Two steps, no new abstraction:

1. Delete `predict_windows.go`, drop the tag from `predict_unix.go`, rename it `predict.go`. It
   compiles against whichever `Session` the platform provides. Verified mechanically by the diff
   above. Rename `predict_windows_test.go` → `predict_test.go` so both platforms run its
   foreign-session tests.
2. Move the 25 shared manager functions into `manager.go`, keeping **one** `Manager` struct there
   (including `prepare prepareFlight` — `prepareFlight` is declared in an untagged file, so it
   exists on every platform and the field is one unused word on unix). Leave the six tier functions
   in per-OS files because only their bodies differ: `Load`, `open`, `SelectTier`, `PrepareTier`,
   `TierReady`, `RemoveTier`, plus the three exclusive functions.

**Why no interface.** A `platform` interface or an embedded core struct would be abstraction for
~14 lines of struct. Go already lets methods of one type be spread across files in a package; the
seam is the file name.

**Deletion test.** Both steps concentrate. Nothing reappears at a call site.

**Test surface.** CI runs `go vet ./...` and `go test ./...` on Linux, macOS arm64 and Windows, each
with a real ONNX Runtime, so the merge is proven on all three. Add one local pre-push check so a
Windows-only compile error is not discovered ten minutes later:
`GOOS=windows CGO_ENABLED=0 go build ./...`. A merged file set must have more deletions than
insertions; if it grows, something was reworded instead of moved.

**Deliberately excluded.** `epcontext_cache.go` (174 lines) and `prepare_flight.go` (51 lines) carry
no build tag but are only reachable from Windows code. Gating them would compile out 225 lines of
dead weight *and delete their Linux/macOS test coverage*, which is the wrong trade. Leave them. If
`prepareFlight` bothers you as misplaced rather than untagged, the honest fix is moving it to
`internal/parallel`, which is a separate change.

---

### 04 — The batch preparation choreography lives outside `infer`

**Verdict:** viable after 03.

**Evidence.** `api/ai_service.go:282-432` is ~110 lines in which the caller must know five things no
signature states: hold `BeginJob` across the whole pipeline; call `InputSize` before building the
budget; construct `NewPreparationBudget`; pair every `budget.Decode` with exactly one `release`
after `RunPrepared` consumes the tensor; keep preparation parallel and inference serial. Only the
gate is enforced, and only on the methods that take it — `Prepare` and `RunPrepared` do not
(`manager_unix.go:178-201`), so "hold the gate" is a comment and an `AGENTS.md` rule. A forgotten
release permanently starves the 256 MiB pool (`preparation_budget.go:85-90`); only double-release is
guarded.

**Why it costs.** Locality: the release discipline and the budget cap live 300 lines away from the
pool they protect, in a transport package. The test double has to imitate four methods
(`BeginJob`, `InputSize`, `Prepare`, `RunPrepared`) to exercise one behaviour.

**Proposed change.** Move the pipeline into `infer` as one operation taking a context and a path and
returning a prepared tensor plus its release, so `InputSize`, `NewPreparationBudget` and `Decode`
stop being public. The release becomes inseparable from the tensor. `api` keeps lease acquisition
and the progress broadcast, exactly as `ExportRun` does today. Do not design the exact signature
until 03 has landed — `manager.go` is the natural home.

**Deletion test.** Delete the decode/prepare section of `aiPredictBatch` — the complexity moves into
`infer` where its invariants already live. Concentrates.

---

### 05 — Four entry points answer "is this a safe path inside the open folder"

**Verdict:** viable, but needs a decision because it contradicts a written convention.

**Evidence.**

| Entry point | Check | Symlinks |
| --- | --- | --- |
| canvas image, thumbnails (`media.go:88-146`) | canonical, 64-link limit | resolved |
| label read / write (`store.go:119-132`) | lexical `filepath.Rel` | followed |
| auto-label predict (`ai_service.go:107-111`) | name filter + `filepath.Join` | followed |
| Wails asset handler (`assets.go:57-69`) | name rules, hand-rolled | followed |

Plus `media.go:89` rechecks `":"` and NUL that `store.go:39` already rejects, and `Store.Dir` is an
exported field, so seven call sites rebuild paths themselves (`media_service.go:89,150,192,265`,
`folder_service.go:290-291`, `ai_service.go:111`, `folder.go:190`).

**Why it costs.** A symlink inside the folder pointing outside it is rejected when the canvas serves
the image and accepted when labels are read or written; `aiPredict` will hand `PredictFile` the
outside target. The name rule exists in three copies, so a change drifts silently.

**Proposed change.** Give `Store` one method that answers the question once — canonical, contained,
regular file — and make `Dir` private. The `canonicalMediaPath` logic moves in; `resolveImagePath`,
`safeJoin` and the redundant recheck go away. The two legitimate `Dir` uses (`warmThumbs`,
`sameFolder`) fold into `WithRead` or the open-lease internals.

**Conflict.** `backend/AGENTS.md` says to "preserve both filename validation and canonical
containment checks in `internal/api/media.go`". Removing the redundant recheck and the fourth copy is
safe regardless; relocating the canonical check is a decision, and it should come with an
`AGENTS.md` edit rather than silently contradicting it.

**Deletion test.** Delete `resolveImagePath` and `safeJoin` — containment consolidates, it does not
disperse.

---

### 06 — The HTTP adapter is a seam nothing in production crosses

**Verdict:** viable, needs a decision. Evidence is stronger than first assessed.

**Evidence.** `Listen()` (`server.go:241`) has **no callers at all** — not in `cmd/`, not in tests.
`Handler()` is called only from tests (13 sites across `media_test.go`, `folder_test.go`,
`folder_service_test.go`, `service_lifecycle_test.go`, `e2e_test.go`). The transport is ~1,562
production lines (`folder.go` 597, `ai.go` 325, `media.go` 209, `server.go` 270, `export.go` 66,
`sse.go` 95) plus ~1,700 test lines, and tests cross it **116 times** against ~62 direct service
calls.

**Why it costs.** Two costs, and the second is the real one. First, a second error taxonomy and
request-decoding layer to maintain for a seam nothing varies across ("one adapter means a
hypothetical seam"). Second — and worse — for the largest workflows the interface under test is not
the interface the product uses, so a regression that only manifests through the Wails binding is
invisible. Because the tests live in `package api`, they also reach into `Server`'s private fields
(`srv.imageLRU`, `srv.thumbs`, `srv.folders.mu`, `srv.ai.BeginJob()`): the struct's internals *are*
the test surface.

**Proposed change.** Two endings, pick one, not a third:

- **Keep and make honest.** Transport tests stay on `httptest` and test HTTP only; behaviour tests
  move to the typed service. The adapter becomes small and real.
- **Delete.** The typed service already carries the same operations, and
  `export_service_test.go` shows the direct style works. `Listen()`, `Handler()` and `sse.go` go
  with it.

**Invariant to write down either way:** the interface is the test surface, and the test surface
should be the seam the product crosses.

**Cost.** ~116 test cases to rewrite if deleted. That is why this is a decision, not a task.

**Conflict.** `docs/site/architecture.mdx` and `backend/AGENTS.md` both bless the current state.
This needs an `AGENTS.md` edit, not a silent contradiction.

---

### 07 — The save-flush ritual is copied at five call sites, and one copy has a hole

**Verdict:** viable, and it has a defect. Highest value per unit of work.

**Evidence.** The rule is: cancel the debounce timer **and** await any in-flight save, in that
order, while `state` still points at the outgoing image. Five copies:

| Site | Timer cancelled | In-flight awaited |
| --- | --- | --- |
| `labels/store.ts:130-131` (navigation) | yes | yes |
| `folder/open.ts:90-91` (folder switch) | yes | yes |
| `classes/panel.ts:219-224` (renumber) | yes | yes |
| `host.ts:123,128` (suspend / resume) | no | yes |
| `folder/actions.ts:40` (clear all labels) | yes | **no** |

`folder/actions.ts` clears the timer but never awaits `state.savePromise`. If a save is already in
flight when the user confirms "delete all labels", that write can land after the wipe and recreate
one `.txt`. Narrow (it needs a save in flight during a confirm dialog) but reachable.

**Why it costs.** Locality: the invariant belongs inside the module that owns the **loaded image**,
not at each caller. Because it is not part of the interface, a sixth call site can be added without
ever learning it — which is exactly how the clear-labels hole appeared.

**Proposed change.** One operation on the loaded-image module that cancels the timer, awaits the
in-flight save and reports success. `state.saveTimer` and `state.savePromise` become private to that
module. The clear-labels bug closes as a side effect.

**Deletion test.** Delete the five copies — the complexity reappears once, in the module.

---

### 08 — The edit lock is re-derived at 25 sites, and its policy lives in a DOM-helpers file

**Verdict:** viable.

**Evidence.** 16 reads of `state.reindexing` and 9 of `state.aiRunning` / `busyWithAutoLabel()`
across nine modules, in four shapes: the boolean alone, the predicate alone, the pair, and a third
predicate `hostActionsActive()`. The predicate is implemented twice with a documented difference:
`shortcutsActive` (`shortcuts.ts:61-82`) and `hostActionsActive` (`host.ts:20-26`) share the same
three clauses (tutorial hidden, not reindexing, no open modal) and differ only in that shortcuts also
honours focus and native keys.

The setter is equally scattered: `state.reindexing = true` in `classes/panel.ts:217`, cleared in a
`finally` at `:257`. A second long-running job would have to reproduce that discipline. And
`busyWithAutoLabel` both tests and toasts — a predicate with a side effect — while living in
`core/ui.ts`, a file otherwise full of DOM helpers.

**Why it costs.** "May I mutate now?" has one answer in the product and 25 expressions in the code,
so they can disagree. Mutators guard inconsistently: `deleteLabel`, `pasteCarryForward` and
`addClass` check internally; `addLabel` (`input.ts:236-254`) and `state.labels.push` in
`autolabel.ts:302` rely on their callers.

**Proposed change.** One module owning the concept of an exclusive operation: it knows the current
lock, answers "can this action start?" once, and runs a job under the lock with guaranteed release.
The toast moves to the single decision point. The policy leaves `core/ui.ts`.

**Deletion test.** Deleting `core/ui.ts` would disperse formatting and toast helpers across fifteen
callers, so the file earns its keep as a namespace; the actionable part is narrower — move the two
domain rules (`busyWithAutoLabel`, `aiErrorMessage` and its error taxonomy) to their owners.

---

### 09 — The loaded image is two indices and a dozen fields spread over five modules

**Verdict:** viable, largest renderer change. Overlaps 07.

**Evidence.** `core/state.ts` exports one mutable object with ~30 fields spanning six domains.
`currentIdx` (the **current image**) has 28 uses; `loadedIdx` (the **loaded image**) has 14; the
rule that the second may lag the first is a comment at `state.ts:27` re-established by hand in
`folder/actions.ts:79-103`, `classes/panel.ts:233-247`, `labels/store.ts:54,173,266` and
`host.ts:73`. Three modules disarm autosave by hand: `loadedIdx = -1` in `actions.ts:45,82` and
`classes/panel.ts:236`, plus `savedSnapshot = null` at `classes/panel.ts:237`. `state.labels` is
mutated directly from four modules.

`state.visible` and `state.rendered` are a derived projection read and written only by
`images/list.ts`, yet they live in the shared object and are reset from `folder/open.ts:124-125`.

**Why it costs.** Correct reasoning in five places at once can only be verified by reading all five.
The 376-line `classes-reindex.test.js` is the receipt that this path is where bugs concentrate.

**Proposed change.** Two moves, smallest first.

1. Pull `visible` and `rendered` into `images/list.ts` as module state. One reader, one writer, and
   the reset belongs with the re-render that replaces them.
2. Fold `loadedIdx`, `savedSnapshot`, `loadToken`, `imgEl`, dimensions and the label history behind
   the loaded-image module's operations, so callers name an operation instead of editing a field.
   This is the same module as 07.

**Deletion test.** Neither move deletes a module; both move state from a shared object into the
module that already owns the logic, which is where locality comes from.

---

### 10 — The label row grammar has four owners, and the image list disagrees with export

**Verdict:** viable, and it has a user-visible symptom.

**Evidence.** Four sites decide independently what a valid **label row** is:

| Owner | Rule |
| --- | --- |
| `label.ParseYoloLine` (`label.go:130-178`) | ≥5 fields, 4 floats, keypoints in groups of 3 |
| `label.ReindexTxtContent` (`meta.go:87-130`) | ≥5 fields, 4 floats; keypoint fields never validated; invalid rows dropped silently |
| `folder.classIDsFromContent` (`folder.go:89-107`) | first field only; no field-count check |
| `export.scanLabelShape` (`options.go:101-153`) | counts fields: 5, or 5+3K, else "other" |

`folder.countNonEmptyLines` (`folder.go:79`) counts *any* non-empty line as a label, and that count
is what the image list, the status dot and the progress percentage display.

| Row | List count | Renumber | Export |
| --- | --- | --- | --- |
| `0 0.5 0.5 0.2 0.2` | 1 | kept | detection |
| `0 0.5 0.5` | 1 | dropped | "other" |
| `0 0.5 0.5 0.2 0.2 0.1 0.1` | 1 | kept | "other" |
| `garbage` | 1 | dropped | "other" |

**Why it costs.** A folder can show "1 label" on an image, count it as labeled in the progress bar,
silently lose that label when a class is deleted, and simultaneously disable `kpt_shape` in the
exported `data.yaml`. The symptom is hard to explain because the four owners each read only the part
they need.

**Proposed change.** `internal/label` already owns conversion; let it own row iteration too — one
scanner yielding the class id and fields of each row it considers valid, with the validity rule
defined once. Each consumer keeps only its own semantics.

**Deletion test.** Delete `countNonEmptyLines`, `classIDsFromContent` and `scanLabelShape`'s field
arithmetic — the grammar consolidates.

**Needs a decision.** Should a 3-field row count as a label at all? The product currently answers
"yes" in one place and "no" in three.

---

### 11 — "Write a file atomically" has three implementations and no copy with both guarantees

**Verdict:** viable, small blast radius.

**Evidence.**

| Path | Temp + fsync | Parent dir fsync | Windows retry |
| --- | --- | --- | --- |
| labels, classes, meta (`folder/file.go:14-56`) | yes | POSIX only | **no** |
| stats.json, settings.json (`cmd/…/native_service.go:154`) | yes | no | **yes** |
| converted model (`infer/converter_*.go`) | no | no | no |

The retry exists only in `cmd/labellabs-wails/replace_windows.go:15`, for a file written once at
settings-save time. Label writes — the ones that happen every 2.5 seconds during editing, exactly
when antivirus and the indexer briefly hold the destination open — have none. The stronger liveness
fix and the stronger durability fix live in different copies.

**Why it costs.** The concept has no owner, so the next atomic write picks whichever variant its
author copies. The converted-model gap is defensible (a large already-written file being moved), but
it is undocumented, so it reads as an accident.

**Proposed change.** One leaf implementation: temp write, fsync, replace with the Windows retry,
parent-dir fsync where the platform has it. The deliberate exception becomes an explicit parameter
or a documented note. `folder`, `cmd` and `infer` all call it.

**Deletion test.** Delete the two extra `replaceFile`s and `writeFileAtomic` — ~120 lines concentrate
into one tested implementation, and nothing reappears.

---

### 12 — The renderer's pure cores are trapped inside side-effect modules

**Verdict:** viable, independent of the others.

**Evidence.** Four separate instances of the same shape:

- **The image filter cannot be tested.** `matchesFilters`, `imgStatus` and `nextFilteredIndex`
  (`images/list.ts:42-101,435-446`) are pure except that `currentSearch()` reads
  `searchInput.value` (`:53-55`). No test covers any of them; the only reference to filtering in the
  suite is `state.visible = []`. Roughly 200 of the file's 492 lines are this pure half.
- **`canvas/geometry.ts` is not pure.** `canvasToImg`/`imgToCanvas` (`:13-19`) read `state.pan` and
  `state.zoom`, so the module the geometry tests exercise is state-coupled — while the operations
  that actually cause bugs are inlined in callers: handle-resize math (`input.ts:222-228`), min/max
  normalisation in `addLabel` (`:243-249`), `cloneLabel` (`store.ts:65-80`), `applyClassMap`
  (`autolabel.ts:256-265`).
- **`labelToYoloLine` is a second implementation of a wire format.** `canvas/geometry.ts:68-90`
  duplicates `label.LabelToYoloLine` (`backend/internal/label/label.go:195`), kept in sync by a
  two-case test, and has exactly one consumer: the "copy YOLO line" context menu
  (`host.ts:59`). The Go constant is even commented `coordPrecision = 6 // labelToYoloLine`. If
  either side changes precision, the menu emits a line that does not match what is saved.
- **`app.ts` is a test fixture.** Its four re-exports (`clampLabel`, `translateLabel`,
  `updateRecentModels`, `thumbnailCacheSize`) are used only by tests. `updateRecentModels` is a pure
  function living inside a 387-line side-effect module, hoisted to the composition root for one
  assertion — and `list.ts:119-134` carries a comment admitting the same pattern for the thumbnail
  LRU cap.

**Why it costs.** Testability, directly: the pure cores cannot be reached without a DOM and a whole-
app import, so the logic that most deserves table tests has none. Meanwhile the operations that
actually produce bugs stay untested because they are inlined at their call sites.

**Proposed change.** Extract the pure cores as small modules with tiny interfaces — a filter
predicate over `(images, filter, search)`, a view transform as an explicit `{zoom, pan}` parameter,
one label-geometry module (clone / normalise / resize / serialise), a `RecentModels` list. Each is
deep by the definition: small interface, all its logic inside. The export-for-test pattern then
disappears because the core is importable directly.

**Deletion test.** Each extraction concentrates: the logic already exists, it is just unreachable.

**Related but not proposed.** The nine-module strongly-connected component
(`labels/store`, `labels/panel`, `images/list`, `folder/actions`, `folder/open`, `folder/session`,
`classes/panel`, `settings/panel`, `ai/autolabel`) is the systemic version of 07, 08 and 09. Breaking
it needs a change feed (`subscribe`) so panels stop being imported by the modules they render — a
much larger inversion than anything above, and it should be considered only after 07–09 land.

---

## Considered and rejected

Recording these so they are not re-suggested.

- **`export.Preview` / `export.Run` orchestration duplication.** Both call `normalizeOptions` and
  `eligibleImages`, so the rule that preview and export agree cannot drift. Not worth changing.
- **Gating `epcontext_cache.go` and `prepare_flight.go` to Windows.** Would compile out 225 lines but
  delete their Linux/macOS test coverage. Wrong trade — see candidate 03.
- **Splitting `core/ui.ts` wholesale.** It is a namespace (18 unrelated exports) earning its keep as
  a namespace; deleting it would disperse helpers across fifteen callers. Only the two domain rules
  move — see candidate 08.
- **A generic `withFolder[T]` wrapper for `serviceFolder`.** Every folder service method repeats
  acquire / check / defer-release. Real, but low value and it obscures the cancellation handling.
- **An embedded `managerCore` struct instead of two `Manager` declarations.** Abstraction for ~14
  lines. See candidate 03.
- **Virtualising the image list.** Already has an explicit `ponytail:` note at `list.ts:224-230` with
  the trigger condition. Not an architecture issue.
- **Splitting `folder/session.ts`.** It mixes key-value persistence, the recent-folders menu and an
  `openFolder` call. Real, but the module is 92 lines; the split buys little on its own.
- **Moving the loading indicator out of `folder/open.ts`.** It would delete one cycle edge
  (`classes/panel → folder/open`), but the edge is a symptom of the SCC, not a cause.

---

## Smaller frictions

Verified, not worth a candidate each.

| Finding | Where |
| --- | --- |
| `classes.json` parsed twice, verbatim, because folder's is unexported | `folder/persistence.go:24-42` vs `export/export.go:338-356` |
| `SaveLabelsBatch` mode unvalidated: anything ≠ `all-force` silently means replace | `folder_service.go:241` |
| `beforeRetire` fires twice; correct only because the hook is idempotent | `api/folder.go:137-143` |
| One hash scheme, two owners: `sha256(abs)[:16]` | `api/folder.go:89-93` vs `folder/folder.go:291-301` |
| Dead exports in `infer` with no out-of-package callers | `Manager.Predict`, `Session.PredictFile`, `RunPreparedMeasured`/`RunTimings`, `Decode`, `Preprocess`, `OpenSession` |
| `cloneLabel` drops `confidence` / `ai_generated` on carry-forward — looks intentional, undocumented | `labels/store.ts:65-80` |
| Test state restore is a shallow `{...state}` copy | `test/js-core.test.js:67,109` |

---

## Ordering

| Order | Candidate | Why here | Blocked by |
| --- | --- | --- | --- |
| 1 | 03 infer twins | Bounded, mechanically verifiable, hottest area | decision |
| 2 | 07 save-flush | One operation, closes a live race | — |
| 3 | 01 folder session | Cheap file move; makes 05 and 06 legible | — |
| 4 | 10 label row grammar | Fixes a user-visible symptom | decision on 3-field rows |
| 5 | 02 typed results | Highest leverage, medium blast radius | — |
| 6 | 11 atomic writes | Self-contained | — |
| 7 | 05 path checks | Security-adjacent | decision + `AGENTS.md` edit |
| 8 | 08 edit lock | After 07, same module | — |
| 9 | 12 renderer pure cores | Independent; parallelisable | — |
| 10 | 04 batch choreography | Needs 03 landed first | 03 |
| 11 | 09 loaded image | Largest renderer change; overlaps 07 | 07 |
| 12 | 06 HTTP adapter | Test rewrite; needs a decision | decision |

---

## Open questions

These need a human, and each one changes what gets built.

1. **Candidate 03 scope.** Merge both the `predict` pair and the `manager` pair in one PR (two
   commits), or `predict` only? *Recommended: both.*
2. **Candidate 03 — the untagged Windows-only files.** Leave `epcontext_cache.go` and
   `prepare_flight.go` alone? *Recommended: yes.*
3. **Candidate 03 — proof.** Existing three-platform CI plus a local `GOOS=windows` build, no new CI
   job? *Recommended: yes.*
4. **Candidate 05 — the `AGENTS.md` rule.** Relocate the canonical containment check into the folder
   package and amend `AGENTS.md`, or leave it in `media.go` and only delete the redundant copies?
   *Recommended: relocate, because label writes currently get the weaker check and that is the
   asymmetry worth fixing.*
5. **Candidate 06 — the HTTP adapter.** Keep it and thin the tests, or delete it? *Recommended: keep
   it for now and move behaviour tests onto the typed service; deleting ~116 tests is a separate
   decision once `Listen()` is confirmed dead everywhere.*
6. **Candidate 10 — row semantics.** Does a 3-field row count as a label? *Recommended: no — a row is
   a label only if the other three owners would accept it, which makes the count, the renumber and
   the export agree.*
