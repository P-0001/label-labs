package e2e

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"os"
	"path/filepath"
	"testing"

	"labellabs-backend/internal/api"
	"labellabs-backend/internal/folder"
	"labellabs-backend/internal/label"
)

const token = "e2e-token"

var ctx = context.Background()

// newServer builds a real in-process server over temp dirs and closes it on cleanup.
func newServer(t *testing.T) *api.Server {
	t.Helper()
	return newServerWith(t, t.TempDir(), t.TempDir())
}

func newServerWith(t *testing.T, journalDir, cacheDir string) *api.Server {
	t.Helper()
	srv := api.New(token, journalDir, cacheDir)
	t.Cleanup(srv.CloseFolder) // idempotent; releases file handles before TempDir removal
	return srv
}

func box(class int, x1, y1, x2, y2 float64) *label.Label {
	return &label.Label{Type: "bbox", ClassID: class, X1: x1, Y1: y1, X2: x2, Y2: y2}
}

func classes(names ...string) []folder.Class {
	out := make([]folder.Class, len(names))
	for i, n := range names {
		out[i] = folder.Class{Name: n, Color: fmt.Sprintf("#%02xffff", i*16)}
	}
	return out
}

func tinyImage(w, h int, seed uint8) image.Image {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.Set(x, y, color.RGBA{R: seed + uint8(x*20), G: seed + uint8(y*20), B: seed, A: 255})
		}
	}
	return img
}

func writePNG(t *testing.T, path string, w, h int, seed uint8) {
	t.Helper()
	var b bytes.Buffer
	if err := png.Encode(&b, tinyImage(w, h, seed)); err != nil {
		t.Fatal(err)
	}
	writeFile(t, path, b.Bytes())
}

func writeJPEG(t *testing.T, path string, w, h int, seed uint8) {
	t.Helper()
	var b bytes.Buffer
	if err := jpeg.Encode(&b, tinyImage(w, h, seed), &jpeg.Options{Quality: 80}); err != nil {
		t.Fatal(err)
	}
	writeFile(t, path, b.Bytes())
}

func writeFile(t *testing.T, path string, data []byte) {
	t.Helper()
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
}

func readText(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// imageDir makes a folder with n 16x16 images: alternating png/jpg named img0..imgN-1.
func imageDir(t *testing.T, n int) string {
	t.Helper()
	dir := t.TempDir()
	for i := 0; i < n; i++ {
		name := filepath.Join(dir, fmt.Sprintf("img%d", i))
		if i%2 == 0 {
			writePNG(t, name+".png", 16, 16, uint8(i*10))
		} else {
			writeJPEG(t, name+".jpg", 16, 16, uint8(i*10))
		}
	}
	return dir
}
