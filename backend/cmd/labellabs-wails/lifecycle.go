package main

import (
	"errors"
	"fmt"
	"sync/atomic"
	"time"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/services/notifications"

	"labellabs-backend/internal/logging"
)

// beginWork marks a long operation in flight; the returned func ends it.
func (s *Service) beginWork() func() {
	s.busy.Add(1)
	return func() { s.busy.Add(-1) }
}

// allowClose decides whether a window close request may proceed. Running work
// is only abandoned after the renderer got the user's confirmation.
func allowClose(busy int32, force bool) bool {
	return busy <= 0 || force
}

func (s *Service) closingAllowed() bool {
	return allowClose(s.busy.Load(), s.forceClose.Load())
}

// QuitConfirmed is called once the user agreed to quit despite running work.
func (s *Service) QuitConfirmed() {
	s.forceClose.Store(true)
	if s.window != nil {
		s.window.Close()
	}
}

// SetFolderOpen enables or disables the menu items that need an open folder.
func (s *Service) SetFolderOpen(open bool) {
	if len(s.folderItems) == 0 {
		return
	}
	application.InvokeSync(func() {
		for _, item := range s.folderItems {
			item.SetEnabled(open)
		}
	})
}

// AutostartStatus reports whether launch-at-login is supported and enabled.
func (s *Service) AutostartStatus() map[string]any {
	if s.app == nil {
		return map[string]any{"supported": false, "enabled": false}
	}
	enabled, err := s.app.Autostart.IsEnabled()
	if err != nil {
		if !isAutostartUnsupported(err) {
			logging.Warn("APP", "autostart status: "+err.Error())
		}
		return map[string]any{"supported": false, "enabled": false}
	}
	return map[string]any{"supported": true, "enabled": enabled}
}

// AutostartSet enables or disables launch-at-login and returns the resulting state.
func (s *Service) AutostartSet(enabled bool) (map[string]any, error) {
	var err error
	if enabled {
		err = s.app.Autostart.EnableWithOptions(application.AutostartOptions{Arguments: []string{minimizedFlag}})
	} else {
		err = s.app.Autostart.Disable()
	}
	now, statusErr := s.app.Autostart.IsEnabled()
	if statusErr != nil {
		now = false
	}
	return map[string]any{"ok": err == nil, "enabled": now}, err
}

func isAutostartUnsupported(err error) bool {
	return errors.Is(err, application.ErrAutostartNotSupported)
}

// notifyBackground raises a native notification only while the window is not
// focused; the in-app toast already covers the focused case.
func (s *Service) notifyBackground(title, body string) {
	if s.notify == nil || (s.focused != nil && s.focused()) {
		return
	}
	s.notify(title, body)
}

// nativeNotifier is a fail-soft wrapper over the Wails notifications service.
// It is started from ApplicationStarted rather than registered as a service: a
// service startup error aborts app.Run, and a registered service would add its
// own methods to the generated bindings.
type nativeNotifier struct {
	ns    *notifications.NotificationService
	ready atomic.Bool
}

func newNativeNotifier() *nativeNotifier {
	return &nativeNotifier{ns: notifications.New()}
}

func (n *nativeNotifier) start(app *application.App) {
	defer func() {
		if r := recover(); r != nil {
			logging.Warn("APP", fmt.Sprintf("notifications init panic: %v", r))
		}
	}()
	if err := n.ns.ServiceStartup(app.Context(), application.ServiceOptions{}); err != nil {
		logging.Warn("APP", "notifications init: "+err.Error())
		return
	}
	n.ready.Store(true)
}

func (n *nativeNotifier) stop() {
	if !n.ready.Swap(false) {
		return
	}
	if err := n.ns.ServiceShutdown(); err != nil {
		logging.Warn("APP", "notifications shutdown: "+err.Error())
	}
}

func (n *nativeNotifier) send(title, body string) {
	if !n.ready.Load() {
		return
	}
	defer func() {
		if r := recover(); r != nil {
			logging.Warn("APP", fmt.Sprintf("notification panic: %v", r))
		}
	}()
	err := n.ns.SendNotification(notifications.NotificationOptions{
		ID:    fmt.Sprintf("labellabs-%d", time.Now().UnixNano()),
		Title: title,
		Body:  body,
	})
	if err != nil {
		logging.Warn("APP", "notification: "+err.Error())
	}
}
