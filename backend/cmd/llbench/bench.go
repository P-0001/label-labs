package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"runtime/metrics"
	"strings"
	"time"

	"labellabs-backend/internal/api"
	"labellabs-backend/internal/export"
	"labellabs-backend/internal/folder"
	"labellabs-backend/internal/infer"
	"labellabs-backend/internal/label"
	"labellabs-backend/internal/logging"
)

type benchConfig struct {
	folder      string
	scenario    string
	cache       string
	outDir      string
	model       string
	repeat      int
	labelW      float64
	labelH      float64
	cold        bool
	save        bool
	yes         bool
	jsonOut     bool
	settle      time.Duration
	imageCount  int
	scenarioRef *scenario
}

type scenario struct {
	name        string
	what        string
	needsOpen   bool
	destructive bool
	run         func(context.Context, *api.Server, *benchConfig, []folder.Image) (string, error)
}

var scenarios = []scenario{
	{name: "open", what: "OpenFolder: directory scan, every .txt read, scan index written", run: benchOpen},
	{name: "refresh", what: "RefreshFolder on the open folder — the label-only refresh path", needsOpen: true, run: benchRefresh},
	{name: "thumbs", what: "the renderer's thumbnail batches (200 names each) across the folder", needsOpen: true, run: benchThumbs},
	{name: "preview", what: "ExportPreview, which rereads every label file (-repeat mimics slider drags)", needsOpen: true, run: benchPreview},
	{name: "savebatch", what: "SaveLabelsBatch over every image — the AI save round-trip", needsOpen: true, destructive: true, run: benchSaveBatch},
	{name: "reindex", what: "ReindexClasses(0): stages, backs up and rewrites every .txt and .ll_meta", needsOpen: true, destructive: true, run: benchReindex},
	{name: "export", what: "ExportRun into -out-dir", needsOpen: true, run: benchExport},
	{name: "aibatch", what: "AIPredictBatch over the folder; needs -model, -save adds the save round-trip", needsOpen: true, run: benchAIBatch},
}

func findScenario(name string) *scenario {
	for i := range scenarios {
		if scenarios[i].name == name {
			return &scenarios[i]
		}
	}
	return nil
}

func runBench(args []string) error {
	var c benchConfig
	fs := flag.NewFlagSet("bench", flag.ExitOnError)
	fs.StringVar(&c.folder, "folder", "", "dataset folder to measure (required)")
	fs.StringVar(&c.scenario, "scenario", "", "what to measure: "+scenarioNames())
	fs.StringVar(&c.cache, "cache", "", "backend cache and journal root (default <temp>/llbench-cache; never the app's real cache)")
	fs.StringVar(&c.outDir, "out-dir", "", "output folder, required by the export scenario")
	fs.StringVar(&c.model, "model", "", "ONNX model path, required by the aibatch scenario")
	fs.IntVar(&c.repeat, "repeat", 1, "repetitions inside the scenario body")
	fs.Float64Var(&c.labelW, "label-width", 1920, "image width assumed by savebatch (only scales the normalized .txt)")
	fs.Float64Var(&c.labelH, "label-height", 1080, "image height assumed by savebatch")
	fs.BoolVar(&c.cold, "cold", false, "wipe the cache root first: no scan index, no thumbnails")
	fs.BoolVar(&c.save, "save", false, "aibatch: also save the predictions back, as the renderer does")
	fs.BoolVar(&c.yes, "yes", false, "allow a scenario that writes to the dataset")
	fs.BoolVar(&c.jsonOut, "json", false, "print one JSON object instead of the report")
	fs.DurationVar(&c.settle, "settle", time.Second, "keep sampling this long after the body returns, to catch background work")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if c.folder == "" {
		return errors.New("-folder is required")
	}
	sc := findScenario(c.scenario)
	if sc == nil {
		return fmt.Errorf("-scenario must be one of: %s", scenarioNames())
	}
	c.scenarioRef = sc
	if (sc.destructive || (sc.name == "aibatch" && c.save)) && !c.yes {
		return fmt.Errorf("scenario %q rewrites label files in %s; pass -yes if that folder is disposable", sc.name, c.folder)
	}
	if c.repeat < 1 {
		return errors.New("-repeat must be at least 1")
	}
	if c.cache == "" {
		c.cache = filepath.Join(os.TempDir(), "llbench-cache")
	}
	if err := c.validatePaths(); err != nil {
		return err
	}
	return bench(&c)
}

func (c benchConfig) validatePaths() error {
	info, err := os.Stat(c.folder)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return fmt.Errorf("%s is not a folder", c.folder)
	}
	if c.scenarioRef.name != "export" {
		return nil
	}
	if c.outDir == "" {
		return errors.New("-out-dir is required by the export scenario")
	}
	// An export into the dataset would feed its own next scan.
	folderAbs, err := filepath.Abs(c.folder)
	if err != nil {
		return err
	}
	outAbs, err := filepath.Abs(c.outDir)
	if err != nil {
		return err
	}
	if rel, err := filepath.Rel(folderAbs, outAbs); err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return fmt.Errorf("-out-dir %s is inside the dataset folder", c.outDir)
	}
	return nil
}

// cacheMarker tags a cache root llbench created, so -cold only ever wipes
// directories it owns and never a real user-data root.
const cacheMarker = ".llbench-cache"

func guardColdWipe(root string) error {
	entries, err := os.ReadDir(root)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if len(entries) == 0 {
		return nil
	}
	if _, err := os.Stat(filepath.Join(root, cacheMarker)); err != nil {
		return fmt.Errorf("-cold refuses to wipe %s: it is not an llbench-created cache (no %s marker); point -cache at a fresh or scratch directory", root, cacheMarker)
	}
	return nil
}

func bench(c *benchConfig) error {
	if c.cold {
		if err := guardColdWipe(c.cache); err != nil {
			return err
		}
		if err := os.RemoveAll(c.cache); err != nil {
			return err
		}
	}
	if err := os.MkdirAll(c.cache, 0755); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(c.cache, cacheMarker), nil, 0644); err != nil {
		return err
	}
	logging.Init(c.cache)
	ctx := context.Background()
	srv := api.New("llbench", filepath.Join(c.cache, "journal"), c.cache)
	defer srv.CloseFolder()

	var images []folder.Image
	if c.scenarioRef.needsOpen {
		opened, err := srv.OpenFolder(ctx, c.folder)
		if err != nil {
			return fmt.Errorf("open %s: %w", c.folder, err)
		}
		images = opened.Images
	}
	c.imageCount = len(images)

	var detail string
	p, err := measure(c.settle, func() error {
		var runErr error
		detail, runErr = c.scenarioRef.run(ctx, srv, c, images)
		return runErr
	})
	if err != nil {
		return err
	}
	report(c, p, detail)
	return nil
}

// peaks is what one scenario cost. Heap and runtime totals come from
// runtime/metrics, which (unlike ReadMemStats) does not stop the world, so
// sampling cannot distort the timing it is measuring.
type peaks struct {
	heap     uint64
	total    uint64
	rss      uint64
	gc       uint64
	duration time.Duration
}

const (
	heapMetric  = "/memory/classes/heap/objects:bytes"
	totalMetric = "/memory/classes/total:bytes"
	gcMetric    = "/gc/cycles/total:gc-cycles"
)

func measure(settle time.Duration, body func() error) (peaks, error) {
	// Start from a collected heap so the peak is the scenario's own, not
	// whatever the preparatory folder open left behind.
	runtime.GC()
	debug.FreeOSMemory()
	samples := []metrics.Sample{
		{Name: heapMetric},
		{Name: totalMetric},
		{Name: gcMetric},
	}
	metrics.Read(samples)
	gcBefore := samples[2].Value.Uint64()

	stop := make(chan struct{})
	done := make(chan peaks, 1)
	go func() {
		s := []metrics.Sample{{Name: heapMetric}, {Name: totalMetric}}
		var p peaks
		ticker := time.NewTicker(20 * time.Millisecond)
		defer ticker.Stop()
		for {
			metrics.Read(s)
			p.heap = max(p.heap, s[0].Value.Uint64())
			p.total = max(p.total, s[1].Value.Uint64())
			p.rss = max(p.rss, currentRSS())
			select {
			case <-stop:
				done <- p
				return
			case <-ticker.C:
			}
		}
	}()

	start := time.Now()
	runErr := body()
	elapsed := time.Since(start)
	// Background work (the thumbnail warm-up, prefetch) outlives the call that
	// started it; its memory belongs to this scenario.
	time.Sleep(settle)
	close(stop)
	p := <-done
	p.duration = elapsed
	metrics.Read(samples)
	p.gc = samples[2].Value.Uint64() - gcBefore
	return p, runErr
}

func report(c *benchConfig, p peaks, detail string) {
	if c.jsonOut {
		out, _ := json.Marshal(map[string]any{
			"scenario":      c.scenarioRef.name,
			"folder":        c.folder,
			"images":        c.imageCount,
			"repeat":        c.repeat,
			"cold":          c.cold,
			"duration_ms":   p.duration.Milliseconds(),
			"peak_heap":     p.heap,
			"peak_go_total": p.total,
			"peak_rss":      p.rss,
			"process_peak":  peakRSS(),
			"gc_cycles":     p.gc,
			"detail":        detail,
			"goos":          runtime.GOOS,
			"workers":       runtime.NumCPU(),
		})
		fmt.Println(string(out))
		return
	}
	fmt.Printf("scenario      %s (%s)\n", c.scenarioRef.name, c.scenarioRef.what)
	fmt.Printf("folder        %s", c.folder)
	if c.imageCount > 0 {
		fmt.Printf("  (%d images listed)", c.imageCount)
	}
	fmt.Printf("\ncache         %s%s\n", c.cache, map[bool]string{true: "  (wiped first)"}[c.cold])
	fmt.Printf("duration      %s\n", p.duration.Round(time.Millisecond))
	fmt.Printf("peak heap     %s   live heap objects\n", humanBytes(p.heap))
	fmt.Printf("peak go total %s   everything the Go runtime has mapped\n", humanBytes(p.total))
	fmt.Printf("peak rss      %s   %s, sampled every 20ms during the scenario\n", humanBytes(p.rss), rssLabel())
	fmt.Printf("process peak  %s   %s high-water mark for the whole process\n", humanBytes(peakRSS()), rssLabel())
	fmt.Printf("gc cycles     %d\n", p.gc)
	if detail != "" {
		fmt.Printf("detail        %s\n", detail)
	}
}

func benchOpen(ctx context.Context, srv *api.Server, c *benchConfig, _ []folder.Image) (string, error) {
	count := 0
	for i := 0; i < c.repeat; i++ {
		opened, err := srv.OpenFolder(ctx, c.folder)
		if err != nil {
			return "", err
		}
		count = opened.Count
	}
	return fmt.Sprintf("%d images listed, %d open(s)", count, c.repeat), nil
}

func benchRefresh(ctx context.Context, srv *api.Server, c *benchConfig, _ []folder.Image) (string, error) {
	count := 0
	for i := 0; i < c.repeat; i++ {
		refreshed, err := srv.RefreshFolder(ctx)
		if err != nil {
			return "", err
		}
		count = refreshed.Count
	}
	return fmt.Sprintf("%d images relisted, %d refresh(es)", count, c.repeat), nil
}

// benchThumbs walks the folder the way the image list does: chunks of
// THUMB_BATCH names, each a single Thumbnails call, while the background
// warm-up started by the preparatory open is still running.
func benchThumbs(ctx context.Context, srv *api.Server, c *benchConfig, images []folder.Image) (string, error) {
	const batch = 200 // src/images/list.ts THUMB_BATCH, and api.maxThumbBatch
	returned, calls := 0, 0
	for round := 0; round < c.repeat; round++ {
		for start := 0; start < len(images); start += batch {
			end := min(start+batch, len(images))
			names := make([]string, 0, end-start)
			for _, im := range images[start:end] {
				names = append(names, im.Name)
			}
			out, err := srv.Thumbnails(ctx, names)
			if err != nil {
				return "", err
			}
			returned += len(out)
			calls++
		}
	}
	return fmt.Sprintf("%d thumbnails over %d batches of up to %d", returned, calls, batch), nil
}

func benchPreview(ctx context.Context, srv *api.Server, c *benchConfig, _ []folder.Image) (string, error) {
	var preview export.PreviewResult
	for i := 0; i < c.repeat; i++ {
		var err error
		preview, err = srv.ExportPreview(ctx, 0.2, "", export.Options{})
		if err != nil {
			return "", err
		}
	}
	return fmt.Sprintf("%d eligible / %d labeled / %d background, %d preview call(s)",
		preview.Total, preview.Labeled, preview.Background, c.repeat), nil
}

func benchSaveBatch(ctx context.Context, srv *api.Server, c *benchConfig, images []folder.Image) (string, error) {
	items := make([]api.BatchLabelItem, 0, len(images))
	for _, im := range images {
		items = append(items, api.BatchLabelItem{
			ImageName: im.Name, ImageWidth: c.labelW, ImageHeight: c.labelH,
			Labels: []*label.Label{{Type: "bbox", ClassID: 0, X1: 10, Y1: 10, X2: 110, Y2: 110}},
		})
	}
	saved, err := srv.SaveLabelsBatch(ctx, "replace", items)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%d images saved, %d labels written", saved.Saved, saved.TotalLabels), nil
}

func benchReindex(ctx context.Context, srv *api.Server, c *benchConfig, _ []folder.Image) (string, error) {
	counts, err := srv.ReindexClasses(ctx, 0)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%d files changed, %d labels dropped, %d files scanned",
		counts["files"], counts["removed"], counts["total"]), nil
}

func benchExport(ctx context.Context, srv *api.Server, c *benchConfig, _ []folder.Image) (string, error) {
	result, err := srv.ExportRun(ctx, c.outDir, 0.2, "", export.Options{})
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%d images to %s (train %d / val %d / test %d)",
		result.Total, result.OutputPath, result.TrainCount, result.ValCount, result.TestCount), nil
}

func benchAIBatch(ctx context.Context, srv *api.Server, c *benchConfig, _ []folder.Image) (string, error) {
	if c.model == "" {
		return "", errors.New("-model is required by the aibatch scenario")
	}
	if _, err := srv.AILoadModel(ctx, c.model); err != nil {
		return "", err
	}
	defer func() { _ = srv.AIUnload(ctx) }()
	out, err := srv.AIPredictBatch(ctx, 0.25, false)
	if err != nil {
		return "", err
	}
	items, _ := out["items"].([]map[string]any)
	detail := fmt.Sprintf("%v of %v processed, %d items held in the reply, %v errors",
		out["processed"], out["total"], len(items), out["errors"])
	if !c.save {
		return detail, nil
	}
	saved, err := srv.SaveLabelsBatch(ctx, "replace", batchItemsFromPredictions(items))
	if err != nil {
		return detail, err
	}
	return detail + fmt.Sprintf("; saved %d images, %d labels", saved.Saved, saved.TotalLabels), nil
}

// batchItemsFromPredictions mirrors what src/ai/autolabel.ts sends back, minus
// the class remapping: the point is the size of the round-trip, not the mapping.
func batchItemsFromPredictions(items []map[string]any) []api.BatchLabelItem {
	out := make([]api.BatchLabelItem, 0, len(items))
	for _, it := range items {
		name, _ := it["image_name"].(string)
		predictions, _ := it["labels"].([]infer.Label)
		labels := make([]*label.Label, 0, len(predictions))
		for _, p := range predictions {
			conf, ai := float64(p.Confidence), p.AIGenerated
			a := &label.Label{
				Type: p.Type, ClassID: p.ClassID,
				X1: float64(p.X1), Y1: float64(p.Y1), X2: float64(p.X2), Y2: float64(p.Y2),
				Confidence: &conf, AIGenerated: &ai,
			}
			for _, k := range p.Keypoints {
				a.Keypoints = append(a.Keypoints, label.Keypoint{X: float64(k.X), Y: float64(k.Y), V: k.V})
			}
			labels = append(labels, a)
		}
		out = append(out, api.BatchLabelItem{
			ImageName: name, Labels: labels,
			ImageWidth: numeric(it["image_width"]), ImageHeight: numeric(it["image_height"]),
		})
	}
	return out
}

func numeric(v any) float64 {
	switch n := v.(type) {
	case int:
		return float64(n)
	case float64:
		return n
	}
	return 0
}
