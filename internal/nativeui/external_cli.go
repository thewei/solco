package nativeui

/**
 * [INPUT]: 依赖 appipc 请求类型、external_terminal.go 的 sameFolder/openTerminalAt、runtime.go 的 applyProjection、herdr.Manager、platform 默认终端注册
 * [OUTPUT]: 对外提供 Shell.RouteOpenFile（MyGo OnOpenFile 接缝）、Shell.HandleIPC（appipc 控制面分发）、classifyOpenPath、shellQuote
 * [POS]: `solco` CLI 与 macOS Finder/Dock 打开目录或可执行脚本（.sh/.command/executable）的统一落点；脚本在对应目录新建终端标签页后等待 shell 就绪并自动执行
 * [PROTOCOL]: 变更时更新此头部，然后检查 CLAUDE.md
 */

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/thewei/solco/internal/appipc"
	"github.com/thewei/solco/internal/herdr"
	"github.com/thewei/solco/internal/platform"
)

const shellCommandWaitTimeout = 5 * time.Second

// RouteOpenFile handles a file or directory handed to Solco by macOS
// (Finder "Open With", Dock drop, or `open -a Solco <path>`).
func (s *Shell) RouteOpenFile(rawPath string) {
	cwd, cmd, err := classifyOpenPath(rawPath)
	if err != nil {
		s.applyOnWindow(func() {
			s.pendingToast = err.Error()
			s.activateWindow()
		})
		return
	}
	s.applyOnWindow(func() {
		if cmd == "" {
			s.openTerminalAt(cwd)
			return
		}
		if s.activeInstance != "" {
			if err := s.openTerminalAndRun(cwd, true, cmd, true); err != nil {
				s.pendingToast = err.Error()
			}
			return
		}
		// Cold launch: wait briefly for the first Herdr instance before running the script.
		go func() {
			deadline := time.Now().Add(revealPendingTTL)
			for time.Now().Before(deadline) {
				time.Sleep(150 * time.Millisecond)
				done := false
				s.applyOnWindow(func() {
					if s.activeInstance == "" {
						return
					}
					done = true
					if err := s.openTerminalAndRun(cwd, true, cmd, true); err != nil {
						s.pendingToast = err.Error()
					}
				})
				if done {
					return
				}
			}
		}()
	})
}

func classifyOpenPath(rawPath string) (cwd string, command string, err error) {
	p := strings.TrimSpace(rawPath)
	if p == "" || strings.ContainsRune(p, 0) {
		return "", "", errors.New("invalid path")
	}
	abs, err := filepath.Abs(p)
	if err != nil {
		return "", "", err
	}
	abs = filepath.Clean(abs)
	info, err := os.Stat(abs)
	if err != nil {
		return "", "", fmt.Errorf("path not found: %s", filepath.Base(abs))
	}
	if info.IsDir() {
		return abs, "", nil
	}
	parent := filepath.Dir(abs)
	if isExecutableOrShellScript(abs, info.Mode()) {
		return parent, shellQuote(abs), nil
	}
	return parent, "", nil
}

func isExecutableOrShellScript(path string, mode os.FileMode) bool {
	if mode&0o111 != 0 {
		return true
	}
	switch strings.ToLower(filepath.Ext(path)) {
	case ".command", ".sh", ".zsh", ".bash", ".tool":
		return true
	default:
		return false
	}
}

func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// openTerminalAndRun opens or creates a Workspace at cwd (optionally opening a
// fresh Tab) and, when command != "", waits for the new pane's shell to be
// ready before sending the command line. Call on the window lane.
func (s *Shell) openTerminalAndRun(cwd string, newTab bool, command string, focus bool) error {
	info, err := os.Stat(cwd)
	if err != nil || !info.IsDir() {
		return fmt.Errorf("directory does not exist: %s", cwd)
	}
	if s.activeInstance == "" {
		return errors.New("no active Herdr session yet")
	}
	if s.activeIsRemote() {
		return errors.New("switch to a local Session to open a local folder")
	}
	if s.runtime == nil {
		return errors.New("Herdr runtime is unavailable")
	}

	s.hideQuickPanel()
	if s.router.Path() != routeWorkspace {
		s.router.Push(routeWorkspace)
	}

	var existing *herdr.Project
	for i := range s.projection.Projects {
		if s.projection.Projects[i].CWD != "" && sameFolder(s.projection.Projects[i].CWD, cwd) {
			p := s.projection.Projects[i]
			existing = &p
			break
		}
	}

	if existing != nil && !newTab && command == "" {
		s.selectProject(existing.ID)
		s.showPaneSurface(s.selectedPaneID)
		if focus {
			s.activateWindow()
		}
		return nil
	}

	instance := s.activeInstance
	prevTabs := map[string]bool{}
	if existing != nil {
		for _, tab := range tabsForProject(s.projection, existing.ID) {
			prevTabs[tab.ID] = true
		}
	}

	var proj herdr.Projection
	if existing == nil {
		proj, err = s.runtime.CreateProject(instance, cwd, filepath.Base(cwd))
	} else {
		proj, err = s.runtime.CreateTab(instance, existing.ID, cwd)
	}
	if err != nil {
		return err
	}
	s.applyMutationResult(proj, true)

	targetPaneID := s.selectedPaneID
	if existing != nil {
		for _, p := range proj.Projects {
			if p.ID != existing.ID {
				continue
			}
			for _, tab := range tabsForProject(proj, p.ID) {
				if !prevTabs[tab.ID] {
					if panes := panesForTab(proj, tab.ID); len(panes) > 0 {
						s.selectTab(tab.ID)
						targetPaneID = panes[0].ID
					}
					break
				}
			}
		}
	}
	s.showPaneSurface(targetPaneID)
	if focus {
		s.activateWindow()
	}

	if command != "" && targetPaneID != "" {
		cmdLine := strings.TrimRight(command, "\r\n") + "\n"
		rt := s.runtime
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), shellCommandWaitTimeout)
			defer cancel()
			deadline := time.Now().Add(shellCommandWaitTimeout)
			for time.Now().Before(deadline) {
				ready, rErr := rt.ShellReady(ctx, instance, targetPaneID)
				if rErr == nil && ready {
					break
				}
				time.Sleep(100 * time.Millisecond)
			}
			if sendErr := rt.SendPaneText(instance, targetPaneID, cmdLine); sendErr != nil {
				slog.Warn("cli run command failed", "pane", targetPaneID, "error", sendErr)
			}
		}()
	}
	return nil
}

// HandleIPC processes a local CLI request from appipc.Server.
func (s *Shell) HandleIPC(_ context.Context, req appipc.Request, version string) appipc.Response {
	type ipcResult struct {
		resp appipc.Response
	}
	ch := make(chan ipcResult, 1)
	done := func(r appipc.Response) {
		select {
		case ch <- ipcResult{resp: r}:
		default:
		}
	}

	switch req.Op {
	case "system.default_terminal.status":
		isDef, handlers, err := platform.DefaultTerminalStatus()
		if err != nil {
			return appipc.ErrResponse(err)
		}
		return appipc.OKResponse(appipc.DefaultTerminalData{
			BundleID:  platform.SolcoBundleID,
			IsDefault: isDef,
			Handlers:  handlers,
		})
	case "system.default_terminal.set":
		if err := platform.SetDefaultTerminal(); err != nil {
			return appipc.ErrResponse(err)
		}
		isDef, handlers, err := platform.DefaultTerminalStatus()
		if err != nil {
			return appipc.OKResponse(appipc.DefaultTerminalData{BundleID: platform.SolcoBundleID, IsDefault: true})
		}
		return appipc.OKResponse(appipc.DefaultTerminalData{
			BundleID:  platform.SolcoBundleID,
			IsDefault: isDef,
			Handlers:  handlers,
		})
	}

	s.applyOnWindow(func() {
		switch req.Op {
		case "ping", "status":
			visible := s.win != nil && s.win.IsVisible()
			done(appipc.OKResponse(appipc.StatusData{
				PID:               os.Getpid(),
				Version:           version,
				ActiveInstance:    s.activeInstance,
				WindowVisible:     visible,
				WorkspaceCount:    len(s.projection.Projects),
				SelectedProjectID: s.selectedProjectID,
				SelectedTabID:     s.selectedTabID,
				SelectedPaneID:    s.selectedPaneID,
			}))

		case "window.show", "window.focus":
			s.activateWindow()
			done(appipc.OKResponse(nil))

		case "window.hide":
			if s.win != nil {
				s.win.Hide()
			}
			done(appipc.OKResponse(nil))

		case "workspace.list":
			out := make([]appipc.WorkspaceInfo, 0, len(s.projection.Projects))
			for _, p := range s.projection.Projects {
				out = append(out, appipc.WorkspaceInfo{
					ID:       p.ID,
					Name:     p.Label,
					CWD:      p.CWD,
					TabCount: len(tabsForProject(s.projection, p.ID)),
					Selected: p.ID == s.selectedProjectID,
				})
			}
			done(appipc.OKResponse(out))

		case "workspace.open":
			cwd := strings.TrimSpace(req.CWD)
			if cwd == "" || !filepath.IsAbs(cwd) {
				done(appipc.ErrResponse(errors.New("cwd must be an absolute directory path")))
				return
			}
			cwd = filepath.Clean(cwd)
			if err := s.openTerminalAndRun(cwd, req.NewTab, req.Command, req.Focus); err != nil {
				done(appipc.ErrResponse(err))
				return
			}
			done(appipc.OKResponse(map[string]string{
				"cwd":        cwd,
				"project_id": s.selectedProjectID,
				"tab_id":     s.selectedTabID,
				"pane_id":    s.selectedPaneID,
			}))

		case "workspace.close":
			targetID := strings.TrimSpace(req.Workspace)
			if targetID == "" {
				targetID = s.selectedProjectID
			}
			for _, p := range s.projection.Projects {
				if p.ID == targetID || (p.CWD != "" && filepath.IsAbs(targetID) && sameFolder(p.CWD, targetID)) {
					targetID = p.ID
					break
				}
			}
			if targetID == "" || !projectExists(s.projection, targetID) {
				done(appipc.ErrResponse(errors.New("workspace not found")))
				return
			}
			if s.runtime == nil || s.activeInstance == "" {
				done(appipc.ErrResponse(errors.New("Herdr runtime is unavailable")))
				return
			}
			proj, err := s.runtime.CloseProject(s.activeInstance, targetID)
			if err != nil {
				done(appipc.ErrResponse(err))
				return
			}
			s.applyMutationResult(proj, true)
			done(appipc.OKResponse(nil))

		case "tab.list":
			projectID := strings.TrimSpace(req.Workspace)
			if projectID == "" {
				projectID = s.selectedProjectID
			}
			tabs := tabsForProject(s.projection, projectID)
			out := make([]appipc.TabInfo, 0, len(tabs))
			for _, t := range tabs {
				out = append(out, appipc.TabInfo{
					ID:        t.ID,
					Title:     t.Label,
					Project:   projectID,
					PaneCount: len(panesForTab(s.projection, t.ID)),
					Selected:  t.ID == s.selectedTabID,
				})
			}
			done(appipc.OKResponse(out))

		case "tab.new":
			project := s.selectedProject()
			if req.Workspace != "" {
				for i := range s.projection.Projects {
					if s.projection.Projects[i].ID == req.Workspace {
						p := s.projection.Projects[i]
						project = &p
						break
					}
				}
			}
			if project == nil {
				done(appipc.ErrResponse(errors.New("no workspace selected")))
				return
			}
			cwd := project.CWD
			if req.CWD != "" {
				cwd = req.CWD
			}
			if err := s.openTerminalAndRun(cwd, true, req.Command, req.Focus); err != nil {
				done(appipc.ErrResponse(err))
				return
			}
			done(appipc.OKResponse(map[string]string{
				"project_id": s.selectedProjectID,
				"tab_id":     s.selectedTabID,
				"pane_id":    s.selectedPaneID,
			}))

		case "tab.select":
			tabID := strings.TrimSpace(req.Tab)
			if tabID == "" || tabByID(s.projection, tabID) == nil {
				done(appipc.ErrResponse(errors.New("tab not found")))
				return
			}
			s.hideQuickPanel()
			if s.router.Path() != routeWorkspace {
				s.router.Push(routeWorkspace)
			}
			s.selectTab(tabID)
			s.showPaneSurface(s.selectedPaneID)
			if req.Focus {
				s.activateWindow()
			}
			done(appipc.OKResponse(nil))

		case "tab.close":
			tabID := strings.TrimSpace(req.Tab)
			if tabID == "" {
				tabID = s.selectedTabID
			}
			if tabID == "" || tabByID(s.projection, tabID) == nil {
				done(appipc.ErrResponse(errors.New("tab not found")))
				return
			}
			if s.runtime == nil || s.activeInstance == "" {
				done(appipc.ErrResponse(errors.New("Herdr runtime is unavailable")))
				return
			}
			proj, err := s.runtime.CloseTab(s.activeInstance, tabID)
			if err != nil {
				done(appipc.ErrResponse(err))
				return
			}
			s.applyMutationResult(proj, true)
			done(appipc.OKResponse(nil))

		case "file.open":
			cwd, cmd, err := classifyOpenPath(req.Path)
			if err != nil {
				done(appipc.ErrResponse(err))
				return
			}
			if err := s.openTerminalAndRun(cwd, req.NewTab || cmd != "", cmd, req.Focus); err != nil {
				done(appipc.ErrResponse(err))
				return
			}
			done(appipc.OKResponse(map[string]string{
				"cwd":        cwd,
				"command":    cmd,
				"project_id": s.selectedProjectID,
				"tab_id":     s.selectedTabID,
				"pane_id":    s.selectedPaneID,
			}))

		default:
			done(appipc.ErrResponse(fmt.Errorf("unknown op %q", req.Op)))
		}
	})

	if s.win == nil {
		// In headless tests applyOnWindow runs synchronously on the caller goroutine.
		select {
		case res := <-ch:
			return res.resp
		default:
			return appipc.ErrResponse(errors.New("window unavailable"))
		}
	}
	res := <-ch
	return res.resp
}
