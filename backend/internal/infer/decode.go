package infer

import (
	"errors"
	"sort"
)

const maxDetections = 300

// Keypoint is one decoded pose keypoint.
type Keypoint struct {
	X float32 `json:"x"`
	Y float32 `json:"y"`
	V int     `json:"v"`
}

// Label is one decoded detection.
type Label struct {
	Type        string     `json:"type"`
	ClassID     int        `json:"class_id"`
	X1          float32    `json:"x1"`
	Y1          float32    `json:"y1"`
	X2          float32    `json:"x2"`
	Y2          float32    `json:"y2"`
	Keypoints   []Keypoint `json:"keypoints,omitempty"`
	Confidence  float32    `json:"confidence"`
	AIGenerated bool       `json:"ai_generated"`
}

type candidate struct {
	Label
	modelX1, modelY1, modelX2, modelY2 float32
}

// Decode converts one YOLOv8/v11 [1, features, candidates] output tensor.
func Decode(output []float32, features, candidates, classCount int, tr Transform, confidence, iouThreshold float32) ([]Label, error) {
	if features <= 4 || candidates <= 0 || classCount <= 0 || len(output) != features*candidates {
		return nil, errors.New("invalid YOLO output shape or class count")
	}
	extra := features - 4 - classCount
	if extra < 0 || extra%3 != 0 || tr.Scale <= 0 {
		return nil, errors.New("unsupported YOLO output layout")
	}
	keypointCount := extra / 3
	get := func(feature, item int) float32 { return output[feature*candidates+item] }

	decoded := make([]candidate, 0)
	for item := 0; item < candidates; item++ {
		classID, score := 0, get(4, item)
		for class := 1; class < classCount; class++ {
			if s := get(4+class, item); s > score {
				classID, score = class, s
			}
		}
		if score <= confidence {
			continue
		}

		cx, cy, w, h := get(0, item), get(1, item), get(2, item), get(3, item)
		c := candidate{
			Label:   Label{Type: "bbox", ClassID: classID, Confidence: score, AIGenerated: true},
			modelX1: cx - w/2, modelY1: cy - h/2, modelX2: cx + w/2, modelY2: cy + h/2,
		}
		c.X1, c.Y1 = unletterbox(c.modelX1, c.modelY1, tr)
		c.X2, c.Y2 = unletterbox(c.modelX2, c.modelY2, tr)
		if keypointCount > 0 {
			c.Type = "pose"
			c.Keypoints = make([]Keypoint, keypointCount)
			for k := 0; k < keypointCount; k++ {
				x, y := unletterbox(get(4+classCount+k*3, item), get(5+classCount+k*3, item), tr)
				v := 1
				if get(6+classCount+k*3, item) > 0.5 {
					v = 2
				}
				c.Keypoints[k] = Keypoint{X: x, Y: y, V: v}
			}
		}
		decoded = append(decoded, c)
	}

	sort.Slice(decoded, func(i, j int) bool { return decoded[i].Confidence > decoded[j].Confidence })
	kept := make([]candidate, 0, min(len(decoded), maxDetections))
	for _, c := range decoded {
		suppressed := false
		for _, previous := range kept {
			if previous.ClassID == c.ClassID && boxIoU(c, previous) > iouThreshold {
				suppressed = true
				break
			}
		}
		if !suppressed {
			kept = append(kept, c)
			if len(kept) == maxDetections {
				break
			}
		}
	}

	result := make([]Label, len(kept))
	for i := range kept {
		result[i] = kept[i].Label
	}
	return result, nil
}

func unletterbox(x, y float32, tr Transform) (float32, float32) {
	x = (x - float32(tr.PadX)) / float32(tr.Scale)
	y = (y - float32(tr.PadY)) / float32(tr.Scale)
	return max(0, min(x, float32(tr.OriginalWidth))), max(0, min(y, float32(tr.OriginalHeight)))
}

func boxIoU(a, b candidate) float32 {
	w := max(0, min(a.modelX2, b.modelX2)-max(a.modelX1, b.modelX1))
	h := max(0, min(a.modelY2, b.modelY2)-max(a.modelY1, b.modelY1))
	intersection := w * h
	union := (a.modelX2-a.modelX1)*(a.modelY2-a.modelY1) + (b.modelX2-b.modelX1)*(b.modelY2-b.modelY1) - intersection
	if union <= 0 {
		return 0
	}
	return intersection / union
}
