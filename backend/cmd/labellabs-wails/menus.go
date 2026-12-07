package main

import (
	"runtime"

	"github.com/wailsapp/wails/v3/pkg/application"
)

// menuActions are the ids emitted on "menu:action"; the renderer switches on them.
var menuActions = []string{
	"open-folder", "refresh-folder", "export", "auto-label", "clear-labels",
	"settings", "shortcuts", "tutorial", "open-data-folder", "about",
}

type contextMenuSpec struct {
	name, menu string
	items      []contextMenuItem
}

// An empty action is a separator.
type contextMenuItem struct{ label, action string }

var contextMenus = []contextMenuSpec{
	{"label-menu", "label", []contextMenuItem{{"Copy YOLO line", "copy-yolo"}, {}, {"Delete label", "delete"}}},
	{"image-menu", "image", []contextMenuItem{{"Open", "open"}, {}, {"Delete image…", "delete"}}},
	{"canvas-menu", "canvas", []contextMenuItem{{"Delete selected box", "delete-selected"}, {"Finish pose", "finish-pose"}, {}, {"Fit to view", "fit"}}},
}

// buildAppMenu returns the application menu and the items that only make sense
// with a folder open.
func buildAppMenu(app *application.App, window func() *application.WebviewWindow, folderDependent func([]*application.MenuItem)) *application.Menu {
	menu := app.Menu.New()
	emit := func(id string) func(*application.Context) {
		return func(*application.Context) { app.Event.Emit("menu:action", id) }
	}
	var gated []*application.MenuItem
	gate := func(item *application.MenuItem) *application.MenuItem {
		gated = append(gated, item.SetEnabled(false))
		return item
	}

	// Closing the window runs the WindowClosing hook, so a running job can veto the quit.
	quit := func(*application.Context) {
		if w := window(); w != nil {
			w.Close()
		}
	}
	darwin := runtime.GOOS == "darwin"
	if darwin {
		// A custom menu replaces Wails' default, which on macOS carries the app menu
		// (Cmd+Q, Hide) and the Edit roles that route Cmd+C/V/X/Z/A to WKWebView. Wails'
		// own Quit role calls App.Quit and would skip the close veto, so quit is custom.
		appMenu := menu.AddSubmenu("Label Labs")
		appMenu.Add("About Label Labs").OnClick(emit("about"))
		appMenu.AddSeparator()
		appMenu.AddRole(application.Hide)
		appMenu.AddRole(application.HideOthers)
		appMenu.AddRole(application.UnHide)
		appMenu.AddSeparator()
		appMenu.Add("Quit Label Labs").SetAccelerator("CmdOrCtrl+Q").OnClick(quit)
	}

	file := menu.AddSubmenu("File")
	file.Add("Open Folder…").SetAccelerator("CmdOrCtrl+O").OnClick(emit("open-folder"))
	gate(file.Add("Refresh Folder")).OnClick(emit("refresh-folder"))
	file.AddSeparator()
	gate(file.Add("Auto-label…")).OnClick(emit("auto-label"))
	gate(file.Add("Export Dataset…")).OnClick(emit("export"))
	file.AddSeparator()
	gate(file.Add("Clear All Labels…")).OnClick(emit("clear-labels"))
	if !darwin {
		file.AddSeparator()
		file.Add("Quit").OnClick(quit)
	}

	if darwin {
		menu.AddRole(application.EditMenu)
	}

	help := menu.AddSubmenu("Help")
	help.Add("Keyboard Shortcuts").OnClick(emit("shortcuts"))
	help.Add("Tutorial").OnClick(emit("tutorial"))
	help.Add("Settings").OnClick(emit("settings"))
	help.Add("Open Data Folder").OnClick(emit("open-data-folder"))
	if !darwin {
		help.AddSeparator()
		help.Add("About Label Labs").OnClick(emit("about"))
	}

	folderDependent(gated)
	return menu
}

func registerContextMenus(app *application.App) {
	for _, spec := range contextMenus {
		menu := app.ContextMenu.New()
		for _, item := range spec.items {
			if item.action == "" {
				menu.AddSeparator()
				continue
			}
			kind, action := spec.menu, item.action
			menu.Add(item.label).OnClick(func(ctx *application.Context) {
				app.Event.Emit("contextmenu:action", map[string]any{"menu": kind, "action": action, "data": ctx.ContextMenuData()})
			})
		}
		app.ContextMenu.Add(spec.name, menu)
	}
}
