package e2e

import (
	"bytes"
	"image"
	_ "image/jpeg"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"labellabs-backend/internal/api"
	exportpkg "labellabs-backend/internal/export"
	"labellabs-backend/internal/folder"
	"labellabs-backend/internal/label"
)

func TestOpenLabelAndMedia(t *testing.T) {
	t.Parallel()
	srv := newServer(t)
	dir := imageDir(t, 3)
	opened, err := srv.OpenFolder(ctx, dir)
	if err != nil || opened.Count != 3 || len(opened.Images) != 3 || len(opened.Recovered) != 0 {
		t.Fatalf("open = %+v, %v", opened, err)
	}
	for _, im := range opened.Images {
		if im.HasTxt || im.LabelCount != 0 {
			t.Fatalf("fresh image already labeled: %+v", im)
		}
	}

	img, err := srv.Image(ctx, "img1.jpg")
	if err != nil {
		t.Fatal(err)
	}
	var got bytes.Buffer
	if _, err := got.ReadFrom(img.Reader()); err != nil {
		t.Fatal(err)
	}
	img.Close()
	if img.MIME != "image/jpeg" || !bytes.Equal(got.Bytes(), []byte(readText(t, filepath.Join(dir, "img1.jpg")))) {
		t.Fatalf("image mime=%q bytes=%d", img.MIME, got.Len())
	}

	th, err := srv.Thumbnail(ctx, "img0.png")
	if err != nil || th.MIME != "image/jpeg" {
		t.Fatalf("thumbnail = %q, %v", th.MIME, err)
	}
	if _, _, err := image.DecodeConfig(bytes.NewReader(th.Data)); err != nil {
		t.Fatalf("thumbnail not decodable: %v", err)
	}
	th.Close()
	uris, err := srv.Thumbnails(ctx, []string{"img0.png", "img2.png", "../escape.png"})
	if err != nil || len(uris) != 2 || !strings.HasPrefix(uris["img0.png"], "data:image/") {
		t.Fatalf("thumbnails = %v, %v", uris, err)
	}

	want := []*label.Label{box(0, 2, 4, 10, 12), box(1, 0, 0, 16, 16)}
	if n, err := srv.WriteLabels(ctx, "img0.png", want, 16, 16); err != nil || n != 2 {
		t.Fatalf("write = %d, %v", n, err)
	}
	wantTxt := "0 0.375000 0.500000 0.500000 0.500000\n1 0.500000 0.500000 1.000000 1.000000\n"
	if txt := readText(t, filepath.Join(dir, "img0.txt")); txt != wantTxt {
		t.Fatalf("img0.txt = %q", txt)
	}
	read, err := srv.ReadLabels(ctx, "img0.png", 16, 16)
	if err != nil || len(read.Labels) != 2 {
		t.Fatalf("read = %+v, %v", read, err)
	}
	for i, l := range read.Labels {
		if l.Type != "bbox" || l.ClassID != want[i].ClassID || l.X1 != want[i].X1 || l.Y2 != want[i].Y2 {
			t.Fatalf("label %d = %+v want %+v", i, l, want[i])
		}
	}
	none, err := srv.ReadLabels(ctx, "img2.png", 16, 16)
	if err != nil || none.Labels == nil || len(none.Labels) != 0 {
		t.Fatalf("unlabeled read = %+v, %v", none, err)
	}

	refreshed, err := srv.RefreshFolder(ctx)
	if err != nil || refreshed.Count != 3 {
		t.Fatalf("refresh = %+v, %v", refreshed, err)
	}
	if im := refreshed.Images[0]; im.Name != "img0.png" || !im.HasTxt || im.LabelCount != 2 || !reflect.DeepEqual(im.ClassIDs, []int{0, 1}) {
		t.Fatalf("refreshed img0 = %+v", im)
	}
	if _, err := srv.Image(ctx, "../outside.png"); err == nil {
		t.Fatal("path traversal accepted")
	}
}

func TestClassLifecycle(t *testing.T) {
	t.Parallel()
	srv := newServer(t)
	dir := imageDir(t, 4)
	if _, err := srv.OpenFolder(ctx, dir); err != nil {
		t.Fatal(err)
	}
	abc := classes("a", "b", "c")
	if err := srv.SaveClasses(ctx, abc); err != nil {
		t.Fatal(err)
	}
	loaded, err := srv.LoadClasses(ctx)
	if err != nil || !reflect.DeepEqual(loaded.Classes, abc) {
		t.Fatalf("classes = %+v, %v", loaded, err)
	}
	// Checked save: stale expectation is rejected and leaves classes unchanged.
	if err := srv.SaveClassesChecked(ctx, classes("x"), classes("stale")); err == nil {
		t.Fatal("stale checked save accepted")
	}
	if cur, _ := srv.LoadClasses(ctx); !reflect.DeepEqual(cur.Classes, abc) {
		t.Fatalf("classes changed by rejected save: %+v", cur)
	}
	abcd := classes("a", "b", "c", "d")
	if err := srv.SaveClassesChecked(ctx, abcd, abc); err != nil {
		t.Fatal(err)
	}
	if err := srv.SaveClassesChecked(ctx, abc, abcd); err != nil {
		t.Fatal(err)
	}

	names := []string{"img0.png", "img1.jpg", "img2.png", "img3.jpg"}
	for i, n := range names {
		if _, err := srv.WriteLabels(ctx, n, []*label.Label{box(0, 2, 4, 10, 12), box(i%3, 0, 0, 16, 16)}, 16, 16); err != nil {
			t.Fatal(err)
		}
	}

	// Delete class b (1): its labels vanish, class c shifts down to 1.
	res, err := srv.DeleteClass(ctx, 1, []folder.Class{abc[0], abc[2]})
	if err != nil || res["files"] != 2 || res["removed"] != 1 || res["total"] != 4 {
		t.Fatalf("delete class = %v, %v", res, err)
	}
	wantTxt := map[string]string{
		"img0.txt": "0 0.375000 0.500000 0.500000 0.500000\n0 0.500000 0.500000 1.000000 1.000000\n",
		"img1.txt": "0 0.375000 0.500000 0.500000 0.500000\n",
		"img2.txt": "0 0.375000 0.500000 0.500000 0.500000\n1 0.500000 0.500000 1.000000 1.000000\n",
		"img3.txt": "0 0.375000 0.500000 0.500000 0.500000\n0 0.500000 0.500000 1.000000 1.000000\n",
	}
	for f, want := range wantTxt {
		if got := readText(t, filepath.Join(dir, f)); got != want {
			t.Fatalf("%s = %q want %q", f, got, want)
		}
	}
	if cur, _ := srv.LoadClasses(ctx); !reflect.DeepEqual(cur.Classes, []folder.Class{abc[0], abc[2]}) {
		t.Fatalf("classes after delete = %+v", cur)
	}
	if _, err := srv.DeleteClass(ctx, -1, nil); err == nil {
		t.Fatal("negative class id accepted")
	}

	// Reindex class 0 (a): lines of class 0 are removed, class 1 shifts to 0.
	res, err = srv.ReindexClasses(ctx, 0)
	if err != nil || res["files"] != 4 || res["total"] != 4 || res["removed"] != 6 {
		t.Fatalf("reindex = %v, %v", res, err)
	}
	if got := readText(t, filepath.Join(dir, "img2.txt")); got != "0 0.500000 0.500000 1.000000 1.000000\n" {
		t.Fatalf("img2.txt after reindex = %q", got)
	}
	if _, err := srv.ReindexClasses(ctx, -1); err == nil {
		t.Fatal("negative reindex accepted")
	}
}

func TestBatchClearGenerateDelete(t *testing.T) {
	t.Parallel()
	srv := newServer(t)
	dir := imageDir(t, 3)
	if _, err := srv.OpenFolder(ctx, dir); err != nil {
		t.Fatal(err)
	}
	items := []api.BatchLabelItem{
		{ImageName: "img0.png", ImageWidth: 16, ImageHeight: 16, Labels: []*label.Label{box(0, 0, 0, 8, 8)}},
		{ImageName: "img1.jpg", ImageWidth: 16, ImageHeight: 16, Labels: []*label.Label{box(1, 0, 0, 16, 8), box(0, 8, 8, 16, 16)}},
	}
	res, err := srv.SaveLabelsBatch(ctx, "all", items)
	if err != nil || !res.OK || res.Saved != 2 || res.TotalLabels != 3 {
		t.Fatalf("batch = %+v, %v", res, err)
	}
	// all-force appends to existing labels instead of replacing them.
	res, err = srv.SaveLabelsBatch(ctx, "all-force", items[:1])
	if err != nil || res.Saved != 1 || res.TotalLabels != 1 {
		t.Fatalf("batch force = %+v, %v", res, err)
	}
	if got := readText(t, filepath.Join(dir, "img0.txt")); strings.Count(got, "\n") != 2 {
		t.Fatalf("img0.txt after force = %q", got)
	}
	r, err := srv.RefreshFolder(ctx)
	if err != nil || r.Images[0].LabelCount != 2 || r.Images[1].LabelCount != 2 || r.Images[2].HasTxt {
		t.Fatalf("refresh after batch = %+v, %v", r, err)
	}

	if n, err := srv.ClearLabels(ctx); err != nil || n != 2 {
		t.Fatalf("clear = %d, %v", n, err)
	}
	for _, f := range []string{"img0.txt", "img1.txt"} {
		if exists(filepath.Join(dir, f)) {
			t.Fatalf("%s survived clear", f)
		}
	}
	if n, err := srv.GenerateEmptyLabels(ctx); err != nil || n != 3 {
		t.Fatalf("generate = %d, %v", n, err)
	}
	r, err = srv.RefreshFolder(ctx)
	if err != nil || r.Count != 3 {
		t.Fatalf("refresh = %+v, %v", r, err)
	}
	for _, im := range r.Images {
		if !im.HasTxt || im.LabelCount != 0 || readText(t, filepath.Join(dir, strings.TrimSuffix(im.Name, filepath.Ext(im.Name))+".txt")) != "" {
			t.Fatalf("generated image = %+v", im)
		}
	}

	if err := srv.DeleteImage(ctx, "img1.jpg"); err != nil {
		t.Fatal(err)
	}
	r, err = srv.RefreshFolder(ctx)
	if err != nil || r.Count != 2 || r.Images[0].Name != "img0.png" || r.Images[1].Name != "img2.png" {
		t.Fatalf("refresh after delete = %+v, %v", r, err)
	}
	if exists(filepath.Join(dir, "img1.jpg")) {
		t.Fatal("deleted image still on disk")
	}
	if _, err := srv.Image(ctx, "img1.jpg"); err == nil {
		t.Fatal("deleted image still served")
	}
	if err := srv.DeleteImage(ctx, "img1.jpg"); err == nil {
		t.Fatal("double delete succeeded")
	}
}

func TestExport(t *testing.T) {
	t.Parallel()
	srv := newServer(t)
	dir := imageDir(t, 5)
	if _, err := srv.OpenFolder(ctx, dir); err != nil {
		t.Fatal(err)
	}
	if err := srv.SaveClasses(ctx, classes("cat", "dog")); err != nil {
		t.Fatal(err)
	}
	for i, n := range []string{"img0.png", "img1.jpg", "img2.png", "img3.jpg"} {
		if _, err := srv.WriteLabels(ctx, n, []*label.Label{box(i%2, 0, 0, 8, 8)}, 16, 16); err != nil {
			t.Fatal(err)
		}
	}
	// img4 stays unlabeled and is a background image.
	opts := exportpkg.Options{ExcludeUnlabeled: true}
	prev, err := srv.ExportPreview(ctx, 0.5, "", opts)
	if err != nil || prev.Total != 4 || prev.Labeled != 4 || prev.Excluded != 1 || prev.Train+prev.Val != 4 || prev.Train == 0 || prev.Val == 0 {
		t.Fatalf("preview = %+v, %v", prev, err)
	}
	if _, err := srv.ExportRun(ctx, "", 0.5, ""); err == nil {
		t.Fatal("empty output path accepted")
	}

	out := filepath.Join(t.TempDir(), "dataset")
	res, err := srv.ExportRun(ctx, out, 0.5, "", opts)
	if err != nil || res.Total != 4 || res.TrainCount != prev.Train || res.ValCount != prev.Val || res.TestCount != 0 {
		t.Fatalf("export = %+v, %v", res, err)
	}
	count := func(rel string) int {
		ents, err := os.ReadDir(filepath.Join(out, rel))
		if err != nil {
			t.Fatal(err)
		}
		return len(ents)
	}
	if count("images/train") != res.TrainCount || count("labels/train") != res.TrainCount ||
		count("images/val") != res.ValCount || count("labels/val") != res.ValCount {
		t.Fatalf("layout mismatch for %+v", res)
	}
	for _, split := range []string{"train", "val"} {
		ents, _ := os.ReadDir(filepath.Join(out, "labels", split))
		for _, e := range ents {
			stem := strings.TrimSuffix(e.Name(), ".txt")
			if txt := readText(t, filepath.Join(out, "labels", split, e.Name())); !strings.HasSuffix(txt, " 0.250000 0.250000 0.500000 0.500000\n") {
				t.Fatalf("%s label = %q", e.Name(), txt)
			}
			matches, _ := filepath.Glob(filepath.Join(out, "images", split, stem+".*"))
			if len(matches) != 1 {
				t.Fatalf("no image for %s/%s", split, stem)
			}
		}
	}
	yaml := readText(t, filepath.Join(out, "data.yaml"))
	for _, want := range []string{"train: images/train", "val: images/val", "nc: 2", `names: ["cat","dog"]`} {
		if !strings.Contains(yaml, want) {
			t.Fatalf("data.yaml missing %q:\n%s", want, yaml)
		}
	}
	if exists(filepath.Join(out, "images", "train", "img4.png")) {
		t.Fatal("excluded unlabeled image exported")
	}
	if _, err := srv.ExportRun(ctx, out, 0.5, "", opts); err == nil {
		t.Fatal("export over an existing dataset accepted")
	}
}

func TestUncleanCloseRecovery(t *testing.T) {
	t.Parallel()
	journal, cache := t.TempDir(), t.TempDir()
	dir := imageDir(t, 2)

	first := newServerWith(t, journal, cache)
	if _, err := first.OpenFolder(ctx, dir); err != nil {
		t.Fatal(err)
	}
	want := []*label.Label{box(2, 1, 2, 9, 10)}
	if _, err := first.WriteLabels(ctx, "img1.jpg", want, 16, 16); err != nil {
		t.Fatal(err)
	}
	first.CloseFolderUnclean()

	second := newServerWith(t, journal, cache)
	opened, err := second.OpenFolder(ctx, dir)
	if err != nil || len(opened.Recovered) != 1 || opened.Recovered[0].Img != "img1.jpg" || !reflect.DeepEqual(opened.Recovered[0].Labels, want) {
		t.Fatalf("recovered = %+v, %v", opened.Recovered, err)
	}
	second.CloseFolder()

	// A clean close leaves nothing to recover.
	third := newServerWith(t, journal, cache)
	opened, err = third.OpenFolder(ctx, dir)
	if err != nil || len(opened.Recovered) != 0 {
		t.Fatalf("recovered after clean close = %+v, %v", opened.Recovered, err)
	}
}

func TestCloseRejectsFurtherWork(t *testing.T) {
	t.Parallel()
	srv := newServer(t)
	dir := imageDir(t, 1)
	if _, err := srv.OpenFolder(ctx, ""); err == nil {
		t.Fatal("empty path accepted")
	}
	if _, err := srv.ReadLabels(ctx, "img0.png", 16, 16); err == nil {
		t.Fatal("read without an open folder succeeded")
	}
	if _, err := srv.OpenFolder(ctx, dir); err != nil {
		t.Fatal(err)
	}
	if st := srv.AIStatus(ctx); st.Loaded {
		t.Fatalf("model loaded unexpectedly: %+v", st)
	}
	srv.CloseFolder()
	select {
	case <-srv.ShutdownRequested():
	default:
		t.Fatal("close did not signal shutdown")
	}
	if _, err := srv.RefreshFolder(ctx); err == nil {
		t.Fatal("refresh after close succeeded")
	}
}

func TestHTTPSmoke(t *testing.T) {
	t.Parallel()
	srv := newServer(t)
	h := srv.Handler()
	do := func(path, auth string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		if auth != "" {
			req.Header.Set("Authorization", auth)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}
	for name, rec := range map[string]*httptest.ResponseRecorder{
		"no auth":    do("/health", ""),
		"wrong auth": do("/health", "Bearer nope"),
		"wrong qs":   do("/health?t=nope", ""),
		"not bearer": do("/health", "Basic "+token),
	} {
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("%s: status %d", name, rec.Code)
		}
	}
	rec := do("/health", "Bearer "+token)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"ok":true`) {
		t.Fatalf("health = %d %s", rec.Code, rec.Body.String())
	}
	if rec := do("/health?t="+token, ""); rec.Code != http.StatusOK {
		t.Fatalf("query token health = %d", rec.Code)
	}
	if rec := do("/no-such-route", "Bearer "+token); rec.Code != http.StatusNotFound {
		t.Fatalf("unknown route = %d", rec.Code)
	}
}
