package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"hash/fnv"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"labellabs-backend/internal/api"
)

func TestResolveDrop(t *testing.T) {
	root := t.TempDir()
	file := filepath.Join(root, "image.jpg")
	if err := os.WriteFile(file, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name, input, want string
	}{
		{"empty", "", ""},
		{"missing", filepath.Join(root, "missing.jpg"), ""},
		{"file", file, root},
		{"directory", root, root},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := (&Service{}).ResolveDrop(tt.input)
			if err != nil {
				t.Fatal(err)
			}
			if got != tt.want {
				t.Fatalf("ResolveDrop(%q) = %q, want %q", tt.input, got, tt.want)
			}
		})
	}
}

func TestPickedPathTreatsCancelAsEmptySelection(t *testing.T) {
	if path, err := pickedPath("", errors.New("cancelled by user")); path != "" || err != nil {
		t.Fatalf("cancel: got (%q, %v), want (\"\", nil)", path, err)
	}
	if path, err := pickedPath("C:\\images", nil); path != "C:\\images" || err != nil {
		t.Fatalf("pick: got (%q, %v)", path, err)
	}
	failure := errors.New("dialog failed")
	if _, err := pickedPath("", failure); !errors.Is(err, failure) {
		t.Fatalf("real errors must survive, got %v", err)
	}
}

func TestResolveWebviewRuntime(t *testing.T) {
	name := "labellabs-wails"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	executable := filepath.Join(t.TempDir(), name)
	runtimePath := filepath.Join(filepath.Dir(executable), "webview2")
	if got := resolveWebviewRuntime(executable); got != "" {
		t.Fatalf("missing runtime resolved to %q", got)
	}
	if err := os.Mkdir(runtimePath, 0o755); err != nil {
		t.Fatal(err)
	}
	// The bundled runtime is Windows-only; its marker file name is fixed on every OS.
	if err := os.WriteFile(filepath.Join(runtimePath, "msedgewebview2.exe"), []byte("runtime"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := resolveWebviewRuntime(executable); got != runtimePath {
		t.Fatalf("present runtime resolved to %q, want %q", got, runtimePath)
	}
}

func TestAppDataPathUsesUserConfigDir(t *testing.T) {
	config := t.TempDir()
	switch runtime.GOOS {
	case "windows":
		t.Setenv("AppData", config)
	case "darwin":
		t.Setenv("HOME", config)
		config = filepath.Join(config, "Library", "Application Support")
	default:
		t.Setenv("XDG_CONFIG_HOME", config)
	}
	got, err := appDataPath()
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(config, "Label Labs"); got != want {
		t.Fatalf("appDataPath() = %q, want %q", got, want)
	}
}

func TestStatsIncrementPersistsRepeatedUpdates(t *testing.T) {
	service := &Service{userData: t.TempDir()}
	for i := int64(1); i <= 3; i++ {
		got, err := service.StatsIncrement(map[string]int64{"viewed": i, "unknown": 100})
		if err != nil {
			t.Fatal(err)
		}
		want := i * (i + 1) / 2
		if got["viewed"] != want {
			t.Fatalf("increment %d produced viewed=%d, want %d", i, got["viewed"], want)
		}
		if got["unknown"] != 0 {
			t.Fatalf("unknown key was persisted: %d", got["unknown"])
		}
	}
	got := service.StatsGet()
	if got["viewed"] != 6 {
		t.Fatalf("StatsGet viewed=%d, want 6", got["viewed"])
	}
	if _, err := os.Stat(service.statsPath()); err != nil {
		t.Fatalf("stats file was not durable: %v", err)
	}
}

func TestTopicChannelCoversEveryBackendEvent(t *testing.T) {
	want := map[string]string{
		"folder":     "folder:progress",
		"export":     "export:progress",
		"ai.batch":   "ai:batch-progress",
		"ai.install": "ai:install-event",
		"save.batch": "labels:saveBatch-progress",
	}
	for topic, channel := range want {
		if got := topicChannel(topic); got != channel {
			t.Fatalf("topicChannel(%q) = %q, want %q", topic, got, channel)
		}
	}
	if got := topicChannel("unknown"); got != "" {
		t.Fatalf("unknown topic mapped to %q", got)
	}
}

func TestHostEventShutdownDrainsCurrentAndDiscardsQueued(t *testing.T) {
	queue := make(chan hostEvent, 2)
	done, exited := make(chan struct{}), make(chan struct{})
	entered, unblock := make(chan struct{}), make(chan struct{})
	calls := 0
	go func() {
		defer close(exited)
		forwardHostEvents(queue, done, func(channel string, data map[string]any) {
			calls++
			if channel != "folder:progress" {
				t.Errorf("channel=%q", channel)
			}
			close(entered)
			<-unblock
		})
	}()
	queue <- hostEvent{topic: "folder", data: map[string]any{"done": 1}}
	<-entered
	queue <- hostEvent{topic: "folder", data: map[string]any{"done": 2}}
	close(done)
	select {
	case <-exited:
		t.Fatal("event worker did not drain current emit")
	default:
	}
	close(unblock)
	select {
	case <-exited:
	case <-time.After(time.Second):
		t.Fatal("event worker did not exit")
	}
	if calls != 1 {
		t.Fatalf("emitted %d events after shutdown", calls)
	}
}

func TestForwardHostEventsStopsWhenQueueCloses(t *testing.T) {
	queue := make(chan hostEvent)
	done := make(chan struct{})
	exited := make(chan struct{})
	emitted := make(chan struct{}, 1)
	go func() {
		defer close(exited)
		forwardHostEvents(queue, done, func(string, map[string]any) {
			emitted <- struct{}{}
		})
	}()
	close(queue)
	select {
	case <-exited:
	case <-time.After(time.Second):
		t.Fatal("event worker did not exit after its queue closed")
	}
	select {
	case <-emitted:
		t.Fatal("closed queue emitted an event")
	default:
	}
}

func TestFindRepoRootWalksAncestors(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "src"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "src", "index.html"), []byte("index"), 0o644); err != nil {
		t.Fatal(err)
	}
	nested := filepath.Join(root, "backend", "cmd", "labellabs-wails")
	if err := os.MkdirAll(nested, 0o755); err != nil {
		t.Fatal(err)
	}
	if got, err := findRepoRoot(nested); err != nil || got != root {
		t.Fatalf("findRepoRoot() = %q, %v; want %q", got, err, root)
	}
}

func TestDevFrontendAssetsServesBuiltBundles(t *testing.T) {
	root := t.TempDir()
	if _, err := devFrontendAssets(root); err == nil || !strings.Contains(err.Error(), "bun run dev:frontend") {
		t.Fatalf("devFrontendAssets() without a build = %v; want an error naming `bun run dev:frontend`", err)
	}
	built := filepath.Join(root, "build", "dev", "src")
	if err := os.MkdirAll(built, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(built, "index.html"), []byte("built"), 0o644); err != nil {
		t.Fatal(err)
	}
	assets, err := devFrontendAssets(root)
	if err != nil {
		t.Fatal(err)
	}
	if data, err := fs.ReadFile(assets, "index.html"); err != nil || string(data) != "built" {
		t.Fatalf("index.html = %q, %v; want the built bundle", data, err)
	}
}

func TestTypedFolderOpenThenClassesLoad(t *testing.T) {
	userData := t.TempDir()
	folder := t.TempDir()
	server := api.New("", filepath.Join(userData, "journal"), userData)
	t.Cleanup(server.CloseFolder)
	service := &Service{server: server, userData: userData}

	if result, err := service.FolderOpen(folder); err != nil || result.Folder != folder {
		t.Fatalf("FolderOpen() = %q, %v; want %q", result.Folder, err, folder)
	}
	if _, err := service.ClassesLoad(); err != nil {
		t.Fatal(err)
	}
}

func TestHostShutdownClearsEventSinkAndClosesFolder(t *testing.T) {
	userData, folderPath := t.TempDir(), t.TempDir()
	server := api.New("", filepath.Join(userData, "journal"), userData)
	if _, err := server.OpenFolder(context.Background(), folderPath); err != nil {
		t.Fatal(err)
	}
	emitted := false
	server.SetEventSink(func(string, map[string]any) { emitted = true })
	eventDone, eventExited := make(chan struct{}), make(chan struct{})
	close(eventExited)
	service := newService(server, userData)
	shutdownHost(service, eventDone, eventExited)
	if err := service.requestContext().Err(); !errors.Is(err, context.Canceled) {
		t.Fatalf("request context was not cancelled: %v", err)
	}
	server.Broadcast("folder", nil)
	if emitted {
		t.Fatal("event sink was not cleared")
	}
	hash := sha256.Sum256([]byte(folderPath))
	clean := filepath.Join(userData, "journal", hex.EncodeToString(hash[:])[:16]+".jsonl.clean")
	if _, err := os.Stat(clean); err != nil {
		t.Fatalf("folder was not closed cleanly: %v", err)
	}
}

func TestTypedServiceErrorDoesNotLeakToken(t *testing.T) {
	secret := "secret-token"
	server := api.New(secret, t.TempDir(), t.TempDir())
	service := &Service{server: server}
	_, err := service.FolderOpen("")
	if err == nil {
		t.Fatal("FolderOpen succeeded for an empty path")
	}
	if strings.Contains(err.Error(), secret) {
		t.Fatalf("token leaked: %v", err)
	}
}

// TestGeneratedBindingsMatchService pins service.ts to the methods Wails
// actually registers. The runtime resolves $Call.ByID against FNV-1a of the
// reflected "<pkgpath>.<Type>.<Method>" (application/bindings.go getMethods),
// and in the linked host executable that pkgpath is "main" — not the module
// path the bindings directory is named after. It is hard-coded because a test
// binary reflects this package under its import path instead. Drift only shows up at
// runtime as "unknown bound method id" when generated bindings still point to
// a renamed method.
func TestGeneratedBindingsMatchService(t *testing.T) {
	source, err := os.ReadFile(filepath.Join("..", "..", "..", "src", "bindings", "labellabs-backend", "cmd", "labellabs-wails", "service.ts"))
	if err != nil {
		t.Fatal(err)
	}
	exports := regexp.MustCompile(`export function (\w+)\(.*\{\s*return \$Call\.(\w+)\((\d*)`).FindAllStringSubmatch(string(source), -1)
	bound := make(map[string]string, len(exports))
	for _, match := range exports {
		if match[2] != "ByID" {
			t.Errorf("%s uses $Call.%s; only ByID is checked against the runtime's method table", match[1], match[2])
			continue
		}
		bound[match[1]] = match[3]
	}
	serviceType := reflect.TypeFor[*Service]()
	for i := range serviceType.NumMethod() {
		name := serviceType.Method(i).Name
		fqn := "main." + serviceType.Elem().Name() + "." + name
		hash := fnv.New32a()
		_, _ = hash.Write([]byte(fqn))
		want := strconv.FormatUint(uint64(hash.Sum32()), 10)
		got, ok := bound[name]
		switch {
		case !ok:
			t.Errorf("%s has no export in service.ts", name)
		case got != want:
			t.Errorf("%s calls $Call.ByID(%s), but the runtime registers %s as %s", name, got, fqn, want)
		}
		delete(bound, name)
	}
	for name := range bound {
		t.Errorf("service.ts exports %s, which *Service does not have", name)
	}
}
