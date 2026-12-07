// The IO half of the YOLO dataset export: listing, copying and data.yaml.
package export

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"

	"labellabs-backend/internal/folder"
	"labellabs-backend/internal/parallel"
)

var exportDestinations = struct {
	sync.Mutex
	paths map[string]struct{}
}{paths: make(map[string]struct{})}

func validateValRatio(valRatio float64) error {
	if math.IsNaN(valRatio) || math.IsInf(valRatio, 0) || valRatio < 0 || valRatio > 1 {
		return errors.New("valRatio must be between 0 and 1")
	}
	return nil
}

func reserveDestination(path string) error {
	exportDestinations.Lock()
	defer exportDestinations.Unlock()
	if _, exists := exportDestinations.paths[path]; exists {
		return errors.New("an export is already running for this destination")
	}
	exportDestinations.paths[path] = struct{}{}
	return nil
}

func releaseDestination(path string) {
	exportDestinations.Lock()
	delete(exportDestinations.paths, path)
	exportDestinations.Unlock()
}

func destinationKey(path string) (string, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	probe := abs
	var suffix []string
	for {
		resolved, resolveErr := filepath.EvalSymlinks(probe)
		if resolveErr == nil {
			key := filepath.Join(append([]string{resolved}, suffix...)...)
			if runtime.GOOS == "windows" {
				key = strings.ToLower(key)
			}
			return key, nil
		}
		parent := filepath.Dir(probe)
		if parent == probe {
			return "", resolveErr
		}
		suffix = append([]string{filepath.Base(probe)}, suffix...)
		probe = parent
	}
}

// Progress is emitted from the bounded worker pool; completed counts are monotonic.
type Progress struct {
	Done    int
	Total   int
	Current string
	Phase   string
}

// Result summarizes a completed export.
type Result struct {
	OutputPath string `json:"output_path"`
	TrainCount int    `json:"train_count"`
	ValCount   int    `json:"val_count"`
	TestCount  int    `json:"test_count"`
	Total      int    `json:"total"`
	Labeled    int    `json:"labeled"`
	Background int    `json:"background"`
}

// PreviewResult is the dry-run summary of what Run would export.
type PreviewResult struct {
	Total       int `json:"total"`
	FolderTotal int `json:"folder_total"`
	Labeled     int `json:"labeled"`
	Background  int `json:"background"`
	Train       int `json:"train"`
	Val         int `json:"val"`
	Test        int `json:"test"`
	Excluded    int `json:"excluded"`
	Keypoints   int `json:"keypoints"`
	// Warning is a non-fatal note about the export, such as unrecognised label rows.
	Warning string `json:"warning,omitempty"`
}

// Preview reports split sizes and label counts without writing anything.
func Preview(srcFolder string, valRatio float64, upToName string, options ...Options) (PreviewResult, error) {
	opts, err := normalizeOptions(valRatio, options)
	if err != nil {
		return PreviewResult{}, err
	}
	if srcFolder == "" {
		return PreviewResult{}, errors.New("source folder not found")
	}
	everything, err := folder.ListImages(srcFolder)
	if err != nil {
		return PreviewResult{}, err
	}
	all, err := SliceUpTo(everything, func(i folder.Image) string { return i.Name }, upToName)
	if err != nil {
		return PreviewResult{}, err
	}
	all, excluded := eligibleImages(all, opts)
	if len(all) > 0 {
		classes, err := loadClasses(srcFolder)
		if err != nil {
			return PreviewResult{}, fmt.Errorf("read classes.json: %w", err)
		}
		if len(classes) == 0 {
			return PreviewResult{}, errors.New("add at least one class before exporting a training dataset")
		}
	}
	shape, err := scanLabelShape(all)
	if err != nil {
		return PreviewResult{}, err
	}
	labeled := 0
	for _, img := range all {
		if img.HasTxt && img.LabelCount > 0 {
			labeled++
		}
	}
	total := len(all)
	val, test := splitCounts(total, valRatio, opts.TestRatio)
	return PreviewResult{
		Total: total, FolderTotal: len(everything), Labeled: labeled, Background: total - labeled,
		Train: total - val - test, Val: val, Test: test, Excluded: excluded, Keypoints: shape.keypoints, Warning: shape.warning,
	}, nil
}

const (
	progressBatch    = 20
	phaseListing     = "listing"
	phaseCopying     = "copying"
	phaseWritingYAML = "writing_yaml"
	trainSplit       = "train"
	valSplit         = "val"
	testSplit        = "test"
	imagesDir        = "images"
	labelsDir        = "labels"
)

// Run writes a training dataset without changing anything in the source folder.
// The destination reservation covers both copying and data.yaml publication.
func Run(srcFolder, dstFolder string, valRatio float64, upToName string, onProgress func(Progress), options ...Options) (Result, error) {
	opts, err := normalizeOptions(valRatio, options)
	if err != nil {
		return Result{}, err
	}
	notify := func(p Progress) {
		if onProgress != nil {
			onProgress(p)
		}
	}
	if srcFolder == "" {
		return Result{}, errors.New("source folder not found")
	}
	notify(Progress{Phase: phaseListing})
	everything, err := folder.ListImages(srcFolder)
	if err != nil {
		return Result{}, err
	}
	all, err := SliceUpTo(everything, func(i folder.Image) string { return i.Name }, upToName)
	if err != nil {
		return Result{}, err
	}
	all, _ = eligibleImages(all, opts)
	if len(all) == 0 {
		return Result{}, errors.New("no eligible images found; label or view images first, or include unlabeled images")
	}
	classes, err := loadClasses(srcFolder)
	if err != nil {
		return Result{}, fmt.Errorf("incomplete export: read classes.json: %w", err)
	}
	if len(classes) == 0 {
		return Result{}, errors.New("add at least one class before exporting a training dataset")
	}
	shape, err := scanLabelShape(all)
	if err != nil {
		return Result{}, err
	}
	names := outputNames(all, opts)
	seed := uint32(DefaultSeed)
	if opts.Seed != nil {
		seed = *opts.Seed
	}
	shuffled := append([]folder.Image(nil), all...)
	ShuffleInPlace(shuffled, NewRNG(seed))
	val, test := splitCounts(len(shuffled), valRatio, opts.TestRatio)
	valImgs := shuffled[:val]
	testImgs := shuffled[val : val+test]
	trainImgs := shuffled[val+test:]
	dstAbs, err := filepath.Abs(dstFolder)
	if err != nil {
		return Result{}, err
	}
	// Resolve symlinks and Windows casing so different spellings still reserve
	// one destination. The path shown to the user keeps their original spelling.
	key, err := destinationKey(dstFolder)
	if err != nil {
		return Result{}, err
	}
	if err := reserveDestination(key); err != nil {
		return Result{}, err
	}
	defer releaseDestination(key)
	// Refuse both current and older export layouts; never delete the user's data
	// or silently combine a previous split with a new export.
	for _, split := range []string{trainSplit, valSplit, testSplit} {
		for _, kind := range []string{imagesDir, labelsDir} {
			for _, dir := range []string{filepath.Join(dstAbs, kind, split), filepath.Join(dstAbs, split, kind)} {
				entries, err := os.ReadDir(dir)
				if err == nil && len(entries) > 0 {
					return Result{}, errors.New("output folder already holds an exported dataset; pick an empty folder")
				}
				if err != nil && !errors.Is(err, os.ErrNotExist) {
					return Result{}, fmt.Errorf("inspect export destination: %w", err)
				}
			}
		}
	}
	if _, err := os.Stat(filepath.Join(dstAbs, "data.yaml")); err == nil {
		return Result{}, errors.New("output folder already holds an exported dataset (data.yaml); pick an empty folder")
	} else if !errors.Is(err, os.ErrNotExist) {
		return Result{}, err
	}
	if err := os.MkdirAll(dstAbs, 0755); err != nil {
		return Result{}, err
	}
	labeled, background, err := copyDataset(dstAbs, trainImgs, valImgs, testImgs, names, opts, shape.keypoints, notify)
	if err != nil {
		return Result{}, err
	}
	total := len(all)
	notify(Progress{Done: total, Total: total, Phase: phaseWritingYAML})
	if err := writeDataYAML(dstAbs, classes, val > 0, test > 0, shape.keypoints); err != nil {
		return Result{}, fmt.Errorf("incomplete export: write data.yaml: %w", err)
	}
	return Result{OutputPath: dstAbs, TrainCount: len(trainImgs), ValCount: val, TestCount: test, Total: total, Labeled: labeled, Background: background}, nil
}

func copyDataset(dstAbs string, trainImgs, valImgs, testImgs []folder.Image, names map[string]string, opts Options, keypoints int, notify func(Progress)) (int, int, error) {
	var labeled, background, done atomic.Int64
	// Full-resolution decoding needs a separate memory cap. Ordinary image/label
	// copies still use the shared IO pool, while at most two conversions run.
	conversionSlots := make(chan struct{}, 2)
	total := len(trainImgs) + len(valImgs) + len(testImgs)
	type splitGroup struct {
		name string
		imgs []folder.Image
	}
	for _, group := range []splitGroup{{trainSplit, trainImgs}, {valSplit, valImgs}, {testSplit, testImgs}} {
		if len(group.imgs) == 0 {
			continue
		}
		imgDir, lblDir := filepath.Join(dstAbs, imagesDir, group.name), filepath.Join(dstAbs, labelsDir, group.name)
		if err := os.MkdirAll(imgDir, 0755); err != nil {
			return 0, 0, err
		}
		if err := os.MkdirAll(lblDir, 0755); err != nil {
			return 0, 0, err
		}
		// Images have globally unique output stems before workers start, so each
		// worker owns its destination files. Progress is an atomic completion tick.
		if err := parallel.Each(len(group.imgs), func(i int) error {
			img := group.imgs[i]
			name := names[img.Name]
			var err error
			if opts.ImageFormat == "original" {
				err = copyFile(img.Path, filepath.Join(imgDir, name))
			} else {
				conversionSlots <- struct{}{}
				err = exportImage(img.Path, filepath.Join(imgDir, name), opts)
				<-conversionSlots
			}
			if err != nil {
				return fmt.Errorf("export image %q: %w", img.Name, err)
			}
			txtSrc := folder.TxtPathFor(img.Path)
			txtDst := filepath.Join(lblDir, strings.TrimSuffix(name, filepath.Ext(name))+".txt")
			_, statErr := os.Stat(txtSrc)
			switch {
			case statErr == nil:
				if err := copyLabel(txtSrc, txtDst, keypoints); err != nil {
					return fmt.Errorf("copy label %q: %w", img.Name, err)
				}
				if img.LabelCount > 0 {
					labeled.Add(1)
				} else {
					background.Add(1)
				}
			case errors.Is(statErr, os.ErrNotExist) && img.HasTxt:
				return fmt.Errorf("label file disappeared for %q", img.Name)
			case errors.Is(statErr, os.ErrNotExist):
				// Only the exported copy receives a background label; the source is read-only.
				if err := os.WriteFile(txtDst, nil, 0644); err != nil {
					return err
				}
				background.Add(1)
			default:
				return statErr
			}
			if n := int(done.Add(1)); n%progressBatch == 0 || n == total {
				notify(Progress{Done: n, Total: total, Current: img.Name, Phase: phaseCopying})
			}
			return nil
		}); err != nil {
			return 0, 0, fmt.Errorf("incomplete export: %s split: %w", group.name, err)
		}
	}
	return int(labeled.Load()), int(background.Load()), nil
}

func loadClasses(srcFolder string) ([]folder.Class, error) {
	b, err := os.ReadFile(filepath.Join(srcFolder, "classes.json"))
	if errors.Is(err, os.ErrNotExist) {
		return []folder.Class{}, nil
	}
	if err != nil {
		return nil, err
	}
	var data struct {
		Classes []folder.Class `json:"classes"`
	}
	if err := json.Unmarshal(b, &data); err != nil {
		return nil, err
	}
	if data.Classes == nil {
		return []folder.Class{}, nil
	}
	return data.Classes, nil
}

// copyLabel copies a label file, padding pose rows to the dataset keypoint count.
func copyLabel(src, dst string, keypoints int) error {
	if keypoints == 0 {
		return copyFile(src, dst)
	}
	data, err := os.ReadFile(src)
	if err != nil {
		return err
	}
	return os.WriteFile(dst, padKeypoints(data, keypoints), 0644)
}

// copyFile streams rather than reading the whole file into memory: with the
// pool running, several 40 MP TIFFs in flight at once would otherwise be
// hundreds of megabytes of transient allocation.
func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.Create(dst)
	if err != nil {
		return err
	}
	closed := false
	defer func() {
		if !closed {
			_ = out.Close()
		}
	}()
	if _, err := io.Copy(out, in); err != nil {
		return err
	}
	closed = true
	return out.Close()
}

// writeDataYAML writes data.yaml. Its path is the absolute output folder so trainers that resolve splits against the
// CWD still work; split paths stay relative to it.
func writeDataYAML(dstAbs string, classes []folder.Class, hasVal, hasTest bool, keypoints int) error {
	names := make([]string, len(classes))
	for i, c := range classes {
		names[i] = c.Name
	}
	valLine := "val: images/val"
	if !hasVal {
		valLine = "# No validation split; validation uses the training images.\nval: images/train"
	}
	yaml := "# Label Labs - Generated YOLO Dataset\npath: " + yamlString(strings.ReplaceAll(dstAbs, "\\", "/")) + "\ntrain: images/train\n" + valLine + "\n"
	if hasTest {
		yaml += "test: images/test\n"
	}
	if keypoints > 0 {
		yaml += fmt.Sprintf("kpt_shape: [%d, 3]\n", keypoints)
	}
	yaml += "\nnc: " + strconv.Itoa(len(names)) + "\nnames: " + yamlStringList(names) + "\n"
	return os.WriteFile(filepath.Join(dstAbs, "data.yaml"), []byte(yaml), 0644)
}

// JSON strings are valid YAML scalars, including apostrophes and newlines.
func yamlStringList(names []string) string {
	if names == nil {
		names = []string{}
	}
	return yamlJSON(names)
}

func yamlString(s string) string { return yamlJSON(s) }

func yamlJSON(v any) string {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(v)
	return strings.TrimRight(buf.String(), "\n")
}
