package main

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"sync"
	"sync/atomic"

	"github.com/wailsapp/wails/v3/pkg/application"

	"labellabs-backend/internal/api"
	exportpkg "labellabs-backend/internal/export"
	"labellabs-backend/internal/folder"
	"labellabs-backend/internal/gpu"
	"labellabs-backend/internal/label"
	"labellabs-backend/internal/settings"
)

// Service is the Wails-bound host API exposed to the renderer.
type Service struct {
	app           *application.App
	server        *api.Server
	userData      string
	statsMu       sync.Mutex
	settingsMu    sync.Mutex
	resources     settings.Resources
	contextMu     sync.RWMutex
	requestCtx    context.Context
	cancelContext context.CancelFunc

	window      *application.WebviewWindow
	folderItems []*application.MenuItem
	busy        atomic.Int32 // long operations in flight
	forceClose  atomic.Bool  // user confirmed quitting despite busy work
	notify      func(title, body string)
	focused     func() bool
}

func newService(server *api.Server, userData string) *Service {
	ctx, cancel := context.WithCancel(context.Background())
	return &Service{server: server, userData: userData, requestCtx: ctx, cancelContext: cancel}
}

func (s *Service) requestContext() context.Context {
	s.contextMu.RLock()
	defer s.contextMu.RUnlock()
	if s.requestCtx == nil {
		return context.Background()
	}
	return s.requestCtx
}

func (s *Service) cancelRequests() {
	s.contextMu.Lock()
	defer s.contextMu.Unlock()
	if s.cancelContext != nil {
		s.cancelContext()
		s.cancelContext = nil
	}
}

func (s *Service) FolderOpen(path string) (api.FolderOpenResult, error) {
	return s.server.OpenFolder(s.requestContext(), path)
}

func (s *Service) FolderRefresh() (api.FolderRefreshResult, error) {
	return s.server.RefreshFolder(s.requestContext())
}

func (s *Service) FolderGenerateEmptyTxt() (map[string]int, error) {
	created, err := s.server.GenerateEmptyLabels(s.requestContext())
	return map[string]int{"created": created}, err
}

func (s *Service) FolderDeleteImage(imageName string) (map[string]bool, error) {
	err := s.server.DeleteImage(s.requestContext(), imageName)
	return map[string]bool{"ok": err == nil}, err
}

func (s *Service) FolderPrefetch(index int) (map[string]bool, error) {
	err := s.server.Prefetch(s.requestContext(), index)
	return map[string]bool{"ok": err == nil}, err
}

func (s *Service) FolderThumbs(names []string) (map[string]any, error) {
	thumbs, err := s.server.Thumbnails(s.requestContext(), names)
	return map[string]any{"thumbs": thumbs}, err
}

func (s *Service) ClassesLoad() (api.ClassesResult, error) {
	return s.server.LoadClasses(s.requestContext())
}

func (s *Service) ClassesSave(classes []folder.Class) (map[string]bool, error) {
	err := s.server.SaveClasses(s.requestContext(), classes)
	return map[string]bool{"ok": err == nil}, err
}

func (s *Service) ClassesDelete(classID int, classes []folder.Class) (map[string]int, error) {
	return s.server.DeleteClass(s.requestContext(), classID, classes)
}

func (s *Service) LabelsRead(imageName string, imgW, imgH int) (api.LabelResult, error) {
	return s.server.ReadLabels(s.requestContext(), imageName, float64(imgW), float64(imgH))
}

func (s *Service) LabelsSave(imageName string, labels []*label.Label, imgW, imgH int) (map[string]any, error) {
	lines, err := s.server.WriteLabels(s.requestContext(), imageName, labels, float64(imgW), float64(imgH))
	return map[string]any{"ok": err == nil, "lines": lines}, err
}

func (s *Service) LabelsSaveBatch(items []api.BatchLabelItem, mode string) (api.BatchLabelResult, error) {
	defer s.beginWork()()
	return s.server.SaveLabelsBatch(s.requestContext(), mode, items)
}

func (s *Service) LabelsClearAll() (map[string]any, error) {
	deleted, err := s.server.ClearLabels(s.requestContext())
	return map[string]any{"ok": err == nil, "deleted": deleted}, err
}

func (s *Service) AIStatus() api.AIStatusResult {
	return s.server.AIStatus(s.requestContext())
}

func (s *Service) AIGPUCheck() map[string]any {
	return s.server.AIGPUCheck(s.requestContext())
}

func (s *Service) AIInstallTier(tier string) (map[string]any, error) {
	defer s.beginWork()()
	err := s.server.AIInstallTier(s.requestContext(), gpu.Tier(tier))
	s.notifyOutcome("Install finished", "Install failed", "Installed the "+tier+" runtime", err)
	return map[string]any{"ok": err == nil, "tier": tier}, err
}

func (s *Service) AISelectTier(tier string) (map[string]any, error) {
	err := s.server.AISelectTier(s.requestContext(), gpu.Tier(tier))
	return map[string]any{"ok": err == nil, "active_tier": tier}, err
}

func (s *Service) AIUninstallTier(tier string) (map[string]any, error) {
	active, err := s.server.AIRemoveTier(s.requestContext(), gpu.Tier(tier))
	return map[string]any{"ok": err == nil, "active_tier": active}, err
}

func (s *Service) AIInstallConverter() (map[string]any, error) {
	defer s.beginWork()()
	err := s.server.AIInstallConverter(s.requestContext())
	s.notifyOutcome("Install finished", "Install failed", "Installed the .pt converter", err)
	return map[string]any{"ok": err == nil}, err
}

func (s *Service) AIUninstallConverter() (map[string]any, error) {
	err := s.server.AIRemoveConverter(s.requestContext())
	return map[string]any{"ok": err == nil}, err
}

func (s *Service) AIInstallCancel() map[string]bool {
	s.server.AICancelInstall(s.requestContext())
	return map[string]bool{"ok": true}
}

func (s *Service) AILoadModel(path string) (map[string]any, error) {
	return s.server.AILoadModel(s.requestContext(), path)
}

func (s *Service) AIPredict(imageName string, confidence float64) (api.AIPredictResult, error) {
	return s.server.AIPredict(s.requestContext(), imageName, float32(confidence))
}

func (s *Service) AIPredictBatch(confidence float64, skipLabeled bool) (map[string]any, error) {
	defer s.beginWork()()
	result, err := s.server.AIPredictBatch(s.requestContext(), float32(confidence), skipLabeled)
	if err != nil {
		s.notifyBackground("Auto-labeling failed", err.Error())
	} else {
		title := "Auto-labeling finished"
		if cancelled, _ := result["cancelled"].(bool); cancelled {
			title = "Auto-labeling cancelled"
		}
		processed, _ := result["processed"].(int)
		s.notifyBackground(title, fmt.Sprintf("Labeled %d images", processed))
	}
	return result, err
}

func (s *Service) ExportPreview(valRatio float64, upTo string, options exportpkg.Options) (any, error) {
	return s.server.ExportPreview(s.requestContext(), valRatio, upTo, options)
}

func (s *Service) ExportRun(outputPath string, valRatio float64, upTo string, options exportpkg.Options) (any, error) {
	defer s.beginWork()()
	result, err := s.server.ExportRun(s.requestContext(), outputPath, valRatio, upTo, options)
	s.notifyOutcome("Export finished", "Export failed", fmt.Sprintf("Exported %d images", result.Total), err)
	return result, err
}

func (s *Service) notifyOutcome(okTitle, failTitle, okBody string, err error) {
	if errors.Is(err, context.Canceled) {
		return
	}
	if err != nil {
		s.notifyBackground(failTitle, err.Error())
		return
	}
	s.notifyBackground(okTitle, okBody)
}

// Version returns the application version.
func (s *Service) Version() string {
	return version
}

// Platform returns the host OS and architecture.
func (s *Service) Platform() map[string]string {
	return map[string]string{"platform": runtime.GOOS, "arch": runtime.GOARCH}
}
