package label

import (
	"regexp"
	"strconv"
	"strings"
)

// MetaEntry is one entry of the .ll_meta/<image>.json "labels" array.
type MetaEntry struct {
	I    int        `json:"i"`
	AI   bool       `json:"ai"`
	Conf *float64   `json:"conf"`
	K    string     `json:"k"`
	Kpts []Keypoint `json:"kpts,omitempty"`
}

// BuildLabelMetaEntries records the extras a .txt line cannot hold: the AI
// flag, confidence and pose keypoint data, keyed by line index.
func BuildLabelMetaEntries(labels []*Label, imgW, imgH float64) []MetaEntry {
	var entries []MetaEntry
	for i, a := range labels {
		aiGen := a.AIGenerated == nil || *a.AIGenerated // JS: a.ai_generated !== false
		// Hand-drawn (no flag) or explicitly not AI, and no confidence:
		// nothing to record (JS: !a.ai_generated && conf === null).
		if a.Confidence == nil && (a.AIGenerated == nil || !*a.AIGenerated) {
			continue
		}
		e := MetaEntry{I: i, AI: aiGen, Conf: a.Confidence, K: LabelFingerprint(a, imgW, imgH)}
		if a.Type == "pose" && len(a.Keypoints) > 0 && aiGen {
			e.Kpts = a.Keypoints
		}
		entries = append(entries, e)
	}
	return entries
}

// ApplyLabelMeta reattaches meta entries to labels read from the .txt, using
// the fingerprint to drop entries whose line no longer matches. Mutates and
// returns labels.
func ApplyLabelMeta(labels []*Label, meta []MetaEntry, imgW, imgH float64) []*Label {
	if len(meta) == 0 {
		return labels
	}
	byIndex := make(map[int]*MetaEntry, len(meta))
	byKey := make(map[string]*MetaEntry, len(meta))
	for i := range meta {
		m := &meta[i]
		byIndex[m.I] = m
		if m.K != "" {
			byKey[m.K] = m
		}
	}
	for i, a := range labels {
		fp := LabelFingerprint(a, imgW, imgH)
		if at, ok := byIndex[i]; ok {
			ai := at.AI
			a.AIGenerated = &ai
			if at.K == fp && at.Conf != nil {
				a.Confidence = at.Conf
			}
			continue
		}
		if m, ok := byKey[fp]; ok {
			ai := m.AI
			a.AIGenerated = &ai
			if m.Conf != nil {
				a.Confidence = m.Conf
			}
		}
	}
	return labels
}

var wsSplitRe = regexp.MustCompile(`\s+`)

// ReindexResult is what ReindexTxtContent changed. Map is
// oldIndex -> newIndex as ordered pairs (a Go map has no stable iteration
// order, and the golden fixture compares pairs, not a map).
type ReindexResult struct {
	Content string
	Map     [][2]int
	Dropped int
}

// ReindexTxtContent drops classID's lines and shifts higher class ids down.
func ReindexTxtContent(content string, classID int) ReindexResult {
	var out []string
	var mapPairs [][2]int
	oldIdx, dropped := 0, 0

	for _, raw := range strings.Split(content, "\n") {
		raw = strings.TrimRight(raw, "\r")
		t := strings.TrimSpace(raw)
		if t == "" {
			continue
		}
		parts := wsSplitRe.Split(t, -1)
		id, err := strconv.Atoi(parts[0])
		valid := err == nil && len(parts) >= 5
		if valid {
			for _, p := range parts[1:5] {
				if _, e := strconv.ParseFloat(p, 64); e != nil {
					valid = false
					break
				}
			}
		}
		if !valid {
			continue
		}
		if id == classID {
			oldIdx++
			dropped++
			continue
		}
		if id > classID {
			parts[0] = strconv.Itoa(id - 1)
		}
		mapPairs = append(mapPairs, [2]int{oldIdx, len(out)})
		oldIdx++
		out = append(out, strings.Join(parts, " "))
	}

	result := ReindexResult{Map: mapPairs, Dropped: dropped}
	if len(out) > 0 {
		result.Content = strings.Join(out, "\n") + "\n"
	}
	return result
}

// ReindexMetaEntries remaps meta entries after ReindexTxtContent.
func ReindexMetaEntries(entries []MetaEntry, classID int, idxMap map[int]int) []MetaEntry {
	var out []MetaEntry
	for _, e := range entries {
		ni, ok := idxMap[e.I]
		if !ok {
			continue
		}
		next := e
		next.I = ni
		if next.K != "" {
			// Shift the fingerprint's leading class id, mirroring
			// parseInt(e.k, 10) on the string's numeric prefix.
			id, rest, ok := leadingInt(next.K)
			if ok && id > classID {
				next.K = strconv.Itoa(id-1) + rest
			}
		}
		out = append(out, next)
	}
	return out
}

// leadingInt extracts the numeric prefix of s the way JS parseInt(s, 10)
// does, returning the value and the remainder of the string after the digits
// actually consumed (mirrors e.k.slice(String(id).length)).
func leadingInt(s string) (int, string, bool) {
	i := 0
	if i < len(s) && (s[i] == '-' || s[i] == '+') {
		i++
	}
	start := i
	for i < len(s) && s[i] >= '0' && s[i] <= '9' {
		i++
	}
	if i == start {
		return 0, s, false
	}
	n, err := strconv.Atoi(s[:i])
	if err != nil {
		return 0, s, false
	}
	// String(id).length may differ from i (e.g. "-0" or leading + sign never
	// appears in our fingerprints, which are always non-negative class ids),
	// but for the general case re-derive the consumed length from String(n).
	consumed := len(strconv.Itoa(n))
	if consumed > len(s) {
		consumed = i
	}
	return n, s[consumed:], true
}
