package folder

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"labellabs-backend/internal/label"
)

func classesFile(folderPath string) string { return filepath.Join(folderPath, classesName) }

// Class is one element of classes.json's "classes" array; its id is its index.
type Class struct {
	Name  string `json:"name"`
	Color string `json:"color"`
}

// loadClasses and SaveClasses do no locking of their own; Store's mutex owns
// classes.json.
func loadClasses(folderPath string) ([]Class, error) {
	b, err := os.ReadFile(classesFile(folderPath))
	if err != nil {
		if os.IsNotExist(err) {
			return []Class{}, nil
		}
		return nil, err
	}
	var data struct {
		Classes []Class `json:"classes"`
	}
	if err := json.Unmarshal(b, &data); err != nil {
		return nil, err
	}
	if data.Classes == nil {
		return []Class{}, nil
	}
	return data.Classes, nil
}

// SaveClasses atomically writes classes.json in folderPath.
func SaveClasses(folderPath string, classes []Class) error {
	return writeJSONFile(classesFile(folderPath), map[string]any{"classes": classes}, true)
}

// writeJSONFile writes tmp-then-rename so readers never see a
// half-written file. Byte parity with JSON.stringify matters here — these
// files are diffed against the JS backend's output: JS never escapes &, <
// or > (Go's encoder does by default) and emits no trailing newline, and
// classes.json is indented while .ll_meta files are compact.
func writeJSONFile(path string, data any, indent bool) error {
	if err := os.MkdirAll(filepath.Dir(path), dirPerm); err != nil {
		return err
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if indent {
		enc.SetIndent("", "  ")
	}
	if err := enc.Encode(data); err != nil {
		return err
	}
	b := bytes.TrimRight(buf.Bytes(), "\n")
	return atomicWriteFile(path, b, filePerm)
}

// ReadLabels reads imageName's labels from its .txt, threading it through
// label.ParseYoloLine and the .ll_meta badges through label.ApplyLabelMeta.
func ReadLabels(folderPath, imageName string, imgW, imgH float64) ([]*label.Label, error) {
	abs := filepath.Join(folderPath, imageName)
	txt := TxtPathFor(abs)
	content, err := os.ReadFile(txt)
	if os.IsNotExist(err) {
		return []*label.Label{}, nil
	}
	if err != nil {
		return nil, err
	}
	labels := parseYoloFile(string(content), imgW, imgH)
	meta, err := readLabelMetaFile(folderPath, imageName)
	if err != nil {
		return nil, err
	}
	return label.ApplyLabelMeta(labels, meta, imgW, imgH), nil
}

func parseYoloFile(content string, imgW, imgH float64) []*label.Label {
	var out []*label.Label
	for _, raw := range strings.Split(content, "\n") {
		raw = strings.TrimRight(raw, "\r")
		if strings.TrimSpace(raw) == "" {
			continue
		}
		if a := label.ParseYoloLine(raw, imgW, imgH); a != nil {
			out = append(out, a)
		}
	}
	if out == nil {
		out = []*label.Label{}
	}
	return out
}

func serializeYoloFile(labels []*label.Label, imgW, imgH float64) string {
	var lines []string
	for _, a := range labels {
		lines = append(lines, label.LabelToYoloLine(a, imgW, imgH))
	}
	if len(lines) == 0 {
		return ""
	}
	return strings.Join(lines, "\n") + "\n"
}

// WriteLabels writes the .txt and .ll_meta files before replacing either
// destination. Caller (Store) holds the write lock for the duration.
func WriteLabels(folderPath, imageName string, labels []*label.Label, imgW, imgH float64) (linesWritten int, err error) {
	abs := filepath.Join(folderPath, imageName)
	txt := TxtPathFor(abs)
	content := serializeYoloFile(labels, imgW, imgH)
	txtTemp, err := writeTempFile(txt, []byte(content), filePerm)
	if err != nil {
		return 0, err
	}
	defer os.Remove(txtTemp)
	meta := metaPathFor(folderPath, imageName)
	metaEntries, err := labelMetaBytes(labels, imgW, imgH)
	if err != nil {
		return 0, err
	}
	if len(metaEntries) != 0 {
		metaTemp, err := writeTempFile(meta, metaEntries, filePerm)
		if err != nil {
			return 0, err
		}
		defer os.Remove(metaTemp)
		if err := replaceFile(txtTemp, txt); err != nil {
			return 0, fmt.Errorf("replace %s: %w", txt, err)
		}
		if err := replaceFile(metaTemp, meta); err != nil {
			return 0, fmt.Errorf("replace %s: %w", meta, err)
		}
	} else {
		// ponytail: two renames are not atomic as a pair on NTFS; the crash
		// window is two syscalls and the journal covers the residue.
		if err := replaceFile(txtTemp, txt); err != nil {
			return 0, fmt.Errorf("replace %s: %w", txt, err)
		}
		if err := removeIfPresent(meta); err != nil {
			return 0, err
		}
	}
	if content == "" {
		return 0, nil
	}
	return strings.Count(content, "\n"), nil
}
