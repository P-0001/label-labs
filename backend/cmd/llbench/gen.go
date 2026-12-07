package main

import (
	"bufio"
	"errors"
	"flag"
	"fmt"
	"image"
	"image/jpeg"
	"math/rand/v2"
	"os"
	"path/filepath"
	"sync/atomic"
	"time"

	"labellabs-backend/internal/folder"
	"labellabs-backend/internal/label"
	"labellabs-backend/internal/parallel"
)

type genConfig struct {
	out             string
	count           int
	width, height   int
	big             int
	bigW, bigH      int
	labeledFraction float64
	aiFraction      float64
	boxes           int
	classes         int
	quality         int
	seed            uint64
	force           bool
	dryRun          bool
}

func runGen(args []string) error {
	var c genConfig
	fs := flag.NewFlagSet("gen", flag.ExitOnError)
	fs.StringVar(&c.out, "out", "", "output folder (required; must be outside the repo)")
	fs.IntVar(&c.count, "count", 10000, "number of ordinary images")
	fs.IntVar(&c.width, "width", 1920, "ordinary image width")
	fs.IntVar(&c.height, "height", 1080, "ordinary image height")
	fs.IntVar(&c.big, "big", 0, "number of large images, on top of -count")
	fs.IntVar(&c.bigW, "big-width", 6000, "large image width")
	fs.IntVar(&c.bigH, "big-height", 4000, "large image height")
	fs.Float64Var(&c.labeledFraction, "labeled", 0.5, "fraction of images that get a .txt (0-1)")
	fs.Float64Var(&c.aiFraction, "ai", 0.25, "fraction of labeled images whose labels are AI-flagged, which is what creates .ll_meta files (0-1)")
	fs.IntVar(&c.boxes, "boxes", 8, "boxes per labeled image")
	fs.IntVar(&c.classes, "classes", 5, "classes in classes.json")
	fs.IntVar(&c.quality, "quality", 85, "JPEG quality")
	fs.Uint64Var(&c.seed, "seed", 1, "seed; the same seed writes byte-identical images")
	fs.BoolVar(&c.force, "force", false, "write into a folder that already contains images")
	fs.BoolVar(&c.dryRun, "dry-run", false, "print the plan and the size estimate, write nothing")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if err := c.validate(); err != nil {
		return err
	}
	return generate(c)
}

func (c genConfig) validate() error {
	switch {
	case c.out == "":
		return errors.New("-out is required")
	case c.count < 0 || c.big < 0 || c.count+c.big == 0:
		return errors.New("-count plus -big must be at least 1")
	case c.width <= 0 || c.height <= 0 || c.bigW <= 0 || c.bigH <= 0:
		return errors.New("image dimensions must be positive")
	case c.labeledFraction < 0 || c.labeledFraction > 1:
		return errors.New("-labeled must be between 0 and 1")
	case c.aiFraction < 0 || c.aiFraction > 1:
		return errors.New("-ai must be between 0 and 1")
	case c.boxes < 0:
		return errors.New("-boxes cannot be negative")
	case c.classes < 1:
		return errors.New("-classes must be at least 1")
	case c.quality < 1 || c.quality > 100:
		return errors.New("-quality must be between 1 and 100")
	}
	return nil
}

// plan is one image to write: a name, its size, and the per-image seed that
// makes both its pixels and its labels reproducible.
type plan struct {
	name          string
	width, height int
	seed          uint64
}

func (c genConfig) plans() []plan {
	out := make([]plan, 0, c.count+c.big)
	for i := 0; i < c.count; i++ {
		out = append(out, plan{fmt.Sprintf("img%06d.jpg", i+1), c.width, c.height, c.seed*1_000_003 + uint64(i)})
	}
	for i := 0; i < c.big; i++ {
		out = append(out, plan{fmt.Sprintf("big%06d.jpg", i+1), c.bigW, c.bigH, c.seed*7_000_003 + uint64(i)})
	}
	return out
}

func generate(c genConfig) error {
	items := c.plans()
	// ~0.35 bytes per pixel at quality 85 for this noise mix, measured on the
	// first run; it is an order-of-magnitude guide, not a promise.
	var pixels int64
	for _, p := range items {
		pixels += int64(p.width) * int64(p.height)
	}
	fmt.Printf("plan: %d images (%d x %dx%d, %d x %dx%d) into %s\n",
		len(items), c.count, c.width, c.height, c.big, c.bigW, c.bigH, c.out)
	fmt.Printf("      %.1f megapixels total, roughly %s on disk\n",
		float64(pixels)/1e6, humanBytes(uint64(float64(pixels)*0.35)))
	fmt.Printf("      %.0f%% labeled, %d boxes each, %.0f%% of those AI-flagged (.ll_meta), %d classes\n",
		c.labeledFraction*100, c.boxes, c.aiFraction*100, c.classes)
	if c.dryRun {
		fmt.Println("dry run: nothing written")
		return nil
	}
	if err := c.prepareDir(); err != nil {
		return err
	}
	if err := folder.SaveClasses(c.out, syntheticClasses(c.classes)); err != nil {
		return fmt.Errorf("write classes.json: %w", err)
	}

	start := time.Now()
	var written, bytes, labeled, withMeta atomic.Int64
	err := parallel.Each(len(items), func(i int) error {
		p := items[i]
		n, err := writeSyntheticJPEG(filepath.Join(c.out, p.name), p, c.quality)
		if err != nil {
			return fmt.Errorf("write %s: %w", p.name, err)
		}
		bytes.Add(n)
		rnd := rand.New(rand.NewPCG(p.seed, 0x9E3779B97F4A7C15))
		if rnd.Float64() < c.labeledFraction && c.boxes > 0 {
			ai := rnd.Float64() < c.aiFraction
			labels := syntheticLabels(rnd, c.boxes, c.classes, p.width, p.height, ai)
			if _, err := folder.WriteLabels(c.out, p.name, labels, float64(p.width), float64(p.height)); err != nil {
				return fmt.Errorf("write labels for %s: %w", p.name, err)
			}
			labeled.Add(1)
			if ai {
				withMeta.Add(1)
			}
		}
		if done := written.Add(1); done%500 == 0 || int(done) == len(items) {
			fmt.Printf("\r      %d/%d images, %s written", done, len(items), humanBytes(uint64(bytes.Load())))
		}
		return nil
	})
	fmt.Println()
	if err != nil {
		return err
	}
	fmt.Printf("done: %d images, %s on disk, %d labeled, %d with .ll_meta, in %s\n",
		written.Load(), humanBytes(uint64(bytes.Load())), labeled.Load(), withMeta.Load(),
		time.Since(start).Round(time.Millisecond))
	return nil
}

// prepareDir refuses to scatter a new dataset through an existing one: a
// half-overwritten folder makes every later measurement unreproducible.
func (c genConfig) prepareDir() error {
	if err := os.MkdirAll(c.out, 0755); err != nil {
		return err
	}
	if c.force {
		return nil
	}
	entries, err := os.ReadDir(c.out)
	if err != nil {
		return err
	}
	for _, e := range entries {
		if !e.IsDir() && folder.IsImage(e.Name()) {
			return fmt.Errorf("%s already contains images; delete it or pass -force", c.out)
		}
	}
	return nil
}

func syntheticClasses(n int) []folder.Class {
	palette := []string{"#ef4444", "#22c55e", "#3b82f6", "#eab308", "#a855f7", "#14b8a6"}
	out := make([]folder.Class, n)
	for i := range out {
		out[i] = folder.Class{Name: fmt.Sprintf("class%d", i), Color: palette[i%len(palette)]}
	}
	return out
}

func syntheticLabels(rnd *rand.Rand, boxes, classes, w, h int, ai bool) []*label.Label {
	out := make([]*label.Label, 0, boxes)
	for i := 0; i < boxes; i++ {
		bw := float64(w) * (0.05 + rnd.Float64()*0.2)
		bh := float64(h) * (0.05 + rnd.Float64()*0.2)
		x1 := rnd.Float64() * (float64(w) - bw)
		y1 := rnd.Float64() * (float64(h) - bh)
		a := &label.Label{Type: "bbox", ClassID: rnd.IntN(classes), X1: x1, Y1: y1, X2: x1 + bw, Y2: y1 + bh}
		if ai {
			conf := 0.5 + rnd.Float64()/2
			yes := true
			a.Confidence, a.AIGenerated = &conf, &yes
		}
		out = append(out, a)
	}
	return out
}

// writeSyntheticJPEG encodes straight into the file: buffering a 24 MP RGBA
// frame is already 96 MB per worker, and a second copy of the encoded bytes
// buys nothing. Returns the file size.
func writeSyntheticJPEG(path string, p plan, quality int) (int64, error) {
	f, err := os.Create(path)
	if err != nil {
		return 0, err
	}
	w := bufio.NewWriterSize(f, 1<<16)
	encodeErr := jpeg.Encode(w, syntheticImage(p), &jpeg.Options{Quality: quality})
	flushErr := w.Flush()
	closeErr := f.Close()
	if err := errors.Join(encodeErr, flushErr, closeErr); err != nil {
		_ = os.Remove(path)
		return 0, err
	}
	info, err := os.Stat(path)
	if err != nil {
		return 0, err
	}
	return info.Size(), nil
}

// syntheticImage paints a smooth two-axis gradient with five bits of
// per-pixel noise. The gradient keeps the DCT blocks photo-like and the noise
// keeps the file from compressing to a size no real photo ever has: pure flat
// colour encodes ~30x smaller than a photo and would make every decode
// benchmark optimistic. Writes into Pix directly — image.Set on 24 MP is
// several seconds of method-call overhead per image.
func syntheticImage(p plan) image.Image {
	img := image.NewRGBA(image.Rect(0, 0, p.width, p.height))
	state := uint32(p.seed) | 1
	for y := 0; y < p.height; y++ {
		row := img.Pix[y*img.Stride : y*img.Stride+p.width*4]
		gy := uint32(y * 180 / p.height)
		for x := 0; x < p.width; x++ {
			state ^= state << 13
			state ^= state >> 17
			state ^= state << 5
			noise := state & 0x1f
			gx := uint32(x * 180 / p.width)
			i := x * 4
			row[i] = uint8(40 + gx + noise)
			row[i+1] = uint8(40 + gy + noise)
			row[i+2] = uint8(40 + (gx+gy)/2 + noise)
			row[i+3] = 255
		}
	}
	return img
}
