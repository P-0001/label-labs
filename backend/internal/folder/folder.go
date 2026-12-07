// Package folder owns the files in the open folder: image listing, .txt label
// files, classes.json and .ll_meta. One process owns them all, so a single
// sync.RWMutex on Store is the whole locking story — no lockfiles.
package folder

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"

	"labellabs-backend/internal/parallel"
)

var imageExts = map[string]bool{
	".jpg": true, ".jpeg": true, ".png": true, ".bmp": true,
	".webp": true, ".tif": true, ".tiff": true,
}

const (
	txtExt      = ".txt"
	classesName = "classes.json"
	filePerm    = 0644
	dirPerm     = 0755
)

// IsImage reports whether name has a supported image extension.
func IsImage(name string) bool {
	return imageExts[strings.ToLower(filepath.Ext(name))]
}

// TxtPathFor returns the .txt label path beside imagePath.
func TxtPathFor(imagePath string) string {
	ext := filepath.Ext(imagePath)
	return imagePath[:len(imagePath)-len(ext)] + txtExt
}

// Image is one listed image and the status of its .txt label file.
type Image struct {
	Name       string `json:"name"`
	Path       string `json:"path"`
	HasTxt     bool   `json:"has_txt"`
	LabelCount int    `json:"label_count"`
	ClassIDs   []int  `json:"class_ids"`
}

func readImageEntryChecked(folderPath, name string) (Image, error) {
	abs := filepath.Join(folderPath, name)
	txt := TxtPathFor(abs)
	img := Image{Name: name, Path: abs, ClassIDs: []int{}}
	var err error
	img.HasTxt, img.LabelCount, img.ClassIDs, err = readLabelFile(txt)
	if os.IsNotExist(err) {
		return img, nil
	}
	return img, err
}

func readLabelFile(path string) (bool, int, []int, error) {
	classIDs := []int{}
	content, err := os.ReadFile(path)
	if err != nil {
		return false, 0, classIDs, err
	}
	text := string(content)
	return true, countNonEmptyLines(text), classIDsFromContent(text), nil
}

func countNonEmptyLines(content string) int {
	n := 0
	for _, line := range strings.Split(content, "\n") {
		if strings.TrimSpace(strings.TrimRight(line, "\r")) != "" {
			n++
		}
	}
	return n
}

func classIDsFromContent(content string) []int {
	seen := map[int]bool{}
	for _, line := range strings.Split(content, "\n") {
		t := strings.TrimSpace(strings.TrimRight(line, "\r"))
		if t == "" {
			continue
		}
		fields := wsSplit(t)
		if id, err := strconv.Atoi(fields[0]); err == nil {
			seen[id] = true
		}
	}
	ids := make([]int, 0, len(seen))
	for id := range seen {
		ids = append(ids, id)
	}
	sort.Ints(ids)
	return ids
}

var wsRe = regexp.MustCompile(`\s+`)

func wsSplit(s string) []string { return wsRe.Split(s, -1) }

// naturalLess mirrors JS localeCompare(undefined, {numeric:true}): digit runs
// compare as numbers so "img2.jpg" sorts before "img10.jpg".
func naturalLess(a, b string) bool {
	ai, bi := 0, 0
	for ai < len(a) && bi < len(b) {
		ac, bc := a[ai], b[bi]
		if isDigit(ac) && isDigit(bc) {
			as, bs := ai, bi
			for ai < len(a) && isDigit(a[ai]) {
				ai++
			}
			for bi < len(b) && isDigit(b[bi]) {
				bi++
			}
			an := strings.TrimLeft(a[as:ai], "0")
			bn := strings.TrimLeft(b[bs:bi], "0")
			if len(an) != len(bn) {
				return len(an) < len(bn)
			}
			if an != bn {
				return an < bn
			}
			continue
		}
		if ac != bc {
			return ac < bc
		}
		ai++
		bi++
	}
	return len(a)-ai < len(b)-bi
}

func isDigit(c byte) bool { return c >= '0' && c <= '9' }

// ListImages lists the folder's images with their label status, without the
// scan-index cache.
// CheckReadable reports whether folderPath can be listed, without scanning it.
func CheckReadable(folderPath string) error {
	f, err := os.Open(folderPath)
	if err != nil {
		return err
	}
	defer f.Close()
	if _, err := f.Readdirnames(1); err != nil && !errors.Is(err, io.EOF) {
		return err
	}
	return nil
}

func ListImages(folderPath string) ([]Image, error) {
	return listImages(folderPath, nil)
}

func listImages(folderPath string, onProgress func(done, total int, current string), cacheRoots ...string) ([]Image, error) {
	entries, err := os.ReadDir(folderPath)
	if err != nil {
		return nil, err
	}
	names := imageNames(entries)
	if onProgress != nil {
		onProgress(0, len(names), "")
	}
	// Every entry reads its own .txt label file, so the reads are independent and
	// latency-bound — the original main-process stall this whole migration
	// started from. Filled by index, then sorted, so the result order does not
	// depend on which worker finished first.
	images := make([]Image, len(names))
	cacheRoot := ""
	if len(cacheRoots) != 0 {
		cacheRoot = cacheRoots[0]
	}
	cached := loadScanIndex(folderPath, cacheRoot)
	// An index written before records went path-free carries a Path in every
	// record; rewrite it once even on a full hit so the slimming reaches it.
	legacyIndex := false
	for _, r := range cached {
		if r.Image.Path != "" {
			legacyIndex = true
			break
		}
	}
	records := make([]scanRecord, len(names))
	cacheableRecords := make([]bool, len(names))
	var done, hits atomic.Int64
	// The increment and the callback share one lock: two workers that tick in one
	// order can otherwise deliver in the other, and a progress bar must only climb.
	var progressMu sync.Mutex
	var firstErr atomic.Pointer[scanError]
	// The worker never returns an error: per-file failures are collected in
	// firstErr so one bad label file does not stop the scan, which makes the
	// error from Each always nil.
	_ = parallel.Each(len(names), func(i int) error {
		name := names[i]
		imagePath := filepath.Join(folderPath, name)
		txtInfo, txtErr := os.Stat(TxtPathFor(imagePath))
		imageInfo, _ := os.Stat(imagePath)
		record := cached[name]
		cacheable := true
		txtStatUsable := txtErr == nil || errors.Is(txtErr, fs.ErrNotExist)
		if txtStatUsable && imageInfo != nil && record.ImageSize == imageInfo.Size() && record.ImageMtime == imageInfo.ModTime().UnixNano() && record.TxtSize == labelFileSize(txtInfo, txtErr) && record.TxtMtime == labelFileMtime(txtInfo, txtErr) {
			images[i] = record.Image
			images[i].Path = imagePath // the index stores Path blank; it is always folderPath+name
			hits.Add(1)
		} else {
			var readErr error
			images[i], readErr = readImageEntryChecked(folderPath, name)
			if readErr != nil && !os.IsNotExist(readErr) {
				firstErr.CompareAndSwap(nil, &scanError{err: fmt.Errorf("read label file for %s: %w", name, readErr)})
			}
			cacheable = readErr == nil
		}
		if cacheable {
			imageSize, imageMtime := fileSignature(imageInfo)
			stored := images[i]
			stored.Path = "" // reconstructible from folderPath+name; persisting it only bloats the index
			records[i] = scanRecord{stored, imageSize, imageMtime, labelFileSize(txtInfo, txtErr), labelFileMtime(txtInfo, txtErr)}
			cacheableRecords[i] = true
		}
		if onProgress != nil {
			progressMu.Lock()
			onProgress(int(done.Add(1)), len(names), names[i])
			progressMu.Unlock()
		}
		return nil
	})
	sort.Slice(images, func(i, j int) bool { return naturalLess(images[i].Name, images[j].Name) })
	// A full-hit scan over a same-sized index is already current — rewriting it
	// is IO and a peak-memory copy for nothing.
	if legacyIndex || int(hits.Load()) != len(names) || len(cached) != len(names) {
		updated := make(map[string]scanRecord, len(names))
		for i, name := range names {
			if cacheableRecords[i] {
				updated[name] = records[i]
			}
		}
		writeScanIndex(folderPath, cacheRoot, updated)
	}
	if scanErr := firstErr.Load(); scanErr != nil {
		return images, scanErr.err
	}
	if len(images) == 0 {
		return nil, nil
	}
	return images, nil
}

type scanRecord struct {
	Image      Image `json:"image"`
	ImageSize  int64 `json:"image_size"`
	ImageMtime int64 `json:"image_mtime_ns"`
	TxtSize    int64 `json:"txt_size"`
	TxtMtime   int64 `json:"txt_mtime_ns"`
}

type scanError struct{ err error }

func labelFileSize(info os.FileInfo, err error) int64 {
	if err != nil || info == nil {
		return -1
	}
	return info.Size()
}

func fileSignature(info os.FileInfo) (int64, int64) {
	if info == nil {
		return -1, -1
	}
	return info.Size(), info.ModTime().UnixNano()
}

func labelFileMtime(info os.FileInfo, err error) int64 {
	if err != nil || info == nil {
		return -1
	}
	return info.ModTime().UnixNano()
}

func scanIndexPath(folderPath, root string) string {
	if root == "" {
		return ""
	}
	abs, err := filepath.Abs(folderPath)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256([]byte(abs))
	return filepath.Join(root, "index", fmt.Sprintf("%x", sum)[:16]+".json")
}

func loadScanIndex(folderPath, root string) map[string]scanRecord {
	out := map[string]scanRecord{}
	path := scanIndexPath(folderPath, root)
	if path == "" {
		return out
	}
	b, err := os.ReadFile(path)
	if err != nil || json.Unmarshal(b, &out) != nil {
		return map[string]scanRecord{}
	}
	return out
}

// writeScanIndex is best-effort: the index is only a cache, and a failed write
// just means the next scan re-reads the label files.
func writeScanIndex(folderPath, root string, records map[string]scanRecord) {
	path := scanIndexPath(folderPath, root)
	if path == "" {
		return
	}
	_ = writeJSONFile(path, records, false)
}

// GenerateEmptyTxt creates an empty .txt for every image that has none,
// marking it a background sample.
func GenerateEmptyTxt(folderPath string) (int, error) {
	entries, err := os.ReadDir(folderPath)
	if err != nil {
		return 0, err
	}
	names := uniqueStemImageNames(entries)
	var created atomic.Int64
	err = parallel.Each(len(names), func(i int) error {
		txt := TxtPathFor(filepath.Join(folderPath, names[i]))
		if _, serr := os.Stat(txt); os.IsNotExist(serr) {
			if werr := atomicWriteFile(txt, []byte{}, filePerm); werr != nil {
				return werr
			}
			created.Add(1)
		}
		return nil
	})
	return int(created.Load()), err
}

// ClearAllLabels deletes every .txt label file and the .ll_meta directory.
func ClearAllLabels(folderPath string) (int, error) {
	entries, err := os.ReadDir(folderPath)
	if err != nil {
		return 0, err
	}
	names := uniqueStemImageNames(entries)
	var deleted atomic.Int64
	err = parallel.Each(len(names), func(i int) error {
		txt := TxtPathFor(filepath.Join(folderPath, names[i]))
		if _, statErr := os.Stat(txt); statErr != nil {
			if os.IsNotExist(statErr) {
				return nil
			}
			return statErr
		}
		if err := os.Remove(txt); err != nil {
			return err
		}
		deleted.Add(1)
		return nil
	})
	if err != nil {
		return int(deleted.Load()), err
	}
	return int(deleted.Load()), removeDirIfPresent(filepath.Join(folderPath, metaDir))
}

func removeDirIfPresent(path string) error {
	if err := os.RemoveAll(path); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

// imageNames pulls the image entries out of a ReadDir result, in directory
// order. Every whole-folder job starts from this list.
func imageNames(entries []os.DirEntry) []string {
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		if !e.IsDir() && IsImage(e.Name()) {
			names = append(names, e.Name())
		}
	}
	return names
}

// uniqueStemImageNames prevents shared stems such as frame.jpg/frame.png
// from racing over the same frame.txt and metadata file.
func uniqueStemImageNames(entries []os.DirEntry) []string {
	names := imageNames(entries)
	seen := make(map[string]struct{}, len(names))
	unique := make([]string, 0, len(names))
	for _, name := range names {
		key := strings.ToLower(TxtPathFor(name))
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		unique = append(unique, name)
	}
	return unique
}
