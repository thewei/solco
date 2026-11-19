package nativeui

/**
 * [INPUT]: 依赖 feedback_ui.go 的 feedbackState（broker 客户端与落点）、internal/feedback 的模型、solco_git_link.go 的 openInSolcoGit、script_actions.go 的 revealInFinder
 * [OUTPUT]: FeedbackBridge（`mygo.BindAs("feedback", …)`）——Snapshot（线程列表[可按 query 搜索] + 选中线程的时间线 + 一次性落点 + MCPBin：随 App 的 solco-hostd 路径，供「Connect an Agent」 + CanManage/RetentionDays）、Answer（可带 ContextRef：用户指给 Agent 的文件/文件夹/Skill）、PickContext（选择器候选）、End、Nav（页面报告当前线程，供标题栏「在浏览器中打开」；手机用它设原生标题栏）、DeleteThreads、Cleanup（dryRun 先数后删）、SetRetention、OpenProject；feedbackBack 事件（手机后退键叫页面回到列表）
 * [POS]: Feedback WebView 页（2026-11-09 决策）的唯一数据与命令口：全部读写走 broker 的回环 HTTP（线程/Ask 状态的唯一所有者在进程外），Solco 不缓存也不重算；broker 不在时返回 online=false 而不是错误；IO 在桥 goroutine 上，窗口线程只被借来读落点与发起 Solco Git 打开；日志不记问题、答案与路径
 * [PROTOCOL]: 变更时更新此头部，然后检查 CLAUDE.md
 */

import (
	"context"
	"errors"
	"os"
	"time"

	"github.com/egoist/mygo"
	"github.com/thewei/solco/internal/feedback"
	"github.com/thewei/solco/internal/hostd"
	"github.com/thewei/solco/internal/solcogit"
)

// feedbackCallTimeout bounds one bridge call (a loopback read or write).
const feedbackCallTimeout = 10 * time.Second

// feedbackBack asks the page to leave its open thread for the list. The phone's bar sends it when Back is pressed
// inside a thread; the desktop has no such bar and never sends it (the generated client still declares it).
var feedbackBack = mygo.NewEvent[string]("feedback:back")

// FeedbackBridge is the page's bound service.
type FeedbackBridge struct{ shell *Shell }

// NewFeedbackBridge binds the page to the shell.
func NewFeedbackBridge(shell *Shell) *FeedbackBridge { return &FeedbackBridge{shell: shell} }

// FeedbackQueued is an answer the phone holds for an unreachable Mac (ids and time only, never the answer text).
type FeedbackQueued struct {
	Ask string `json:"ask"`
	At  int64  `json:"at"`
}

// FeedbackUnsent is an answer the Host refused: the Ask closed or is gone.
type FeedbackUnsent struct {
	Ask    string `json:"ask"`
	Reason string `json:"reason"`
}

// FeedbackView is everything the page draws, one value per read.
type FeedbackView struct {
	Theme string `json:"theme"`
	// Online is false while no process serves the broker; the page shows its
	// offline state and keeps polling.
	Online  bool                     `json:"online"`
	Threads []feedback.ThreadSummary `json:"threads"`
	Waiting int                      `json:"waiting"`
	// Selected is the thread Detail belongs to ("" = none).
	Selected string           `json:"selected"`
	Detail   *feedback.Thread `json:"detail,omitempty"`
	// Focus is a landing a notification or link asked for, delivered once.
	Focus *feedbackFocus `json:"focus,omitempty"`
	// CanOpenGit says Solco Git is on this machine (the thread header's
	// "open project" menu offers it).
	CanOpenGit bool `json:"canOpenGit"`
	// MCPBin is the feedback MCP server's executable (this app's solco-hostd,
	// `feedback-mcp`), the one fact the "Connect an Agent" dialog cannot know
	// itself; "" outside an app bundle (a dev run), where the page shows the
	// standard install path.
	MCPBin string `json:"mcpBin,omitempty"`
	// CanManage says the page may delete threads and set the keep-for window (always true on the desktop; the phone
	// asks its Host's feedbackManage capability).
	CanManage bool `json:"canManage"`
	// Stale (phone only) is when this copy was saved, unix ms: the Host could not be reached and the page shows what the
	// phone last held, read-only. Zero = live.
	Stale int64 `json:"stale,omitempty"`
	// Refreshing (phone only) marks a stale copy that is shown only while the live read is still on its way (the
	// first read of an open that took longer than a moment): the page reads again at once, draws no "can't reach your
	// Mac" banner and keeps its write buttons.
	Refreshing bool `json:"refreshing,omitempty"`
	// Queued (phone only) names the Asks whose answer waits on the phone for the Mac: the page freezes those forms and
	// offers Edit. Unsent (phone only) lists answers the Host refused since the last read, each reported once.
	Queued []FeedbackQueued `json:"queued,omitempty"`
	Unsent []FeedbackUnsent `json:"unsent,omitempty"`
	// CanPick says the answer form may offer the file / Skill picker (always true on the desktop; the phone follows
	// the Host's feedbackContext capability).
	CanPick bool `json:"canPick"`
	// RetentionDays is how long finished threads are kept (0 = forever).
	RetentionDays int `json:"retentionDays,omitempty"`
}

// Snapshot reads the thread list and, for the thread the page is on, its
// timeline. selected is client-local navigation; a pending Focus overrides it. query narrows the list to the threads
// whose text contains it.
func (b *FeedbackBridge) Snapshot(ctx context.Context, selected, query string) (FeedbackView, error) {
	s := b.shell
	view := FeedbackView{Threads: []feedback.ThreadSummary{}, CanManage: true, CanPick: true}
	var client *feedback.Client
	s.callOnWindow(func() {
		view.Theme = s.chatBridgeTheme()
		view.CanOpenGit = s.solcoGitReady()
		view.MCPBin = feedbackMCPBin()
		client = s.feedback.client
		if f := s.feedback.focus; f.Thread != "" {
			view.Focus = &f
			selected = f.Thread
			s.feedback.focus = feedbackFocus{}
		}
	})
	if client == nil {
		return view, nil
	}
	ctx, cancel := context.WithTimeout(ctx, feedbackCallTimeout)
	defer cancel()
	snap, err := feedback.ReadSnapshotQuery(ctx, client, selected, query)
	view.Online, view.Threads, view.Waiting, view.Selected, view.Detail = snap.Online, snap.Threads, snap.Waiting, snap.Selected, snap.Detail
	view.RetentionDays = snap.RetentionDays
	return view, err
}

// feedbackMCPBin locates the bundled solco-hostd next to the running app, the
// binary every other Agent's MCP configuration has to name.
func feedbackMCPBin() string {
	exe, err := os.Executable()
	if err != nil {
		return ""
	}
	bin, _ := hostd.Locate(exe)
	return bin
}

func (b *FeedbackBridge) call(ctx context.Context, fn func(context.Context, *feedback.Client) error) error {
	client := b.shell.feedback.client
	if client == nil {
		return feedback.ErrOffline
	}
	ctx, cancel := context.WithTimeout(ctx, feedbackCallTimeout)
	defer cancel()
	return fn(ctx, client)
}

// Answer delivers the user's answers to a pending Ask, or to an expired one
// as a late answer.
func (b *FeedbackBridge) Answer(ctx context.Context, askID string, answers map[string]feedback.Answer, attachments []feedback.Attachment, refs []feedback.ContextRef) error {
	return b.call(ctx, func(ctx context.Context, c *feedback.Client) error {
		return c.Answer(ctx, askID, answers, attachments, refs)
	})
}

// End closes an Ask without an answer.
func (b *FeedbackBridge) End(ctx context.Context, askID string) error {
	return b.call(ctx, func(ctx context.Context, c *feedback.Client) error {
		return c.End(ctx, askID)
	})
}

// Nav is the page's report of the thread it shows ("" = the list) and its title. The desktop keeps the thread id for
// the title bar's "open in browser" button; the phone's controller answers the same call by setting its native bar.
func (b *FeedbackBridge) Nav(_ context.Context, thread, title string) error {
	_ = title
	s := b.shell
	s.applyOnWindow(func() { s.feedback.current = thread })
	return nil
}

// CancelQueued takes a phone-queued answer back for editing. The desktop sends at once and queues nothing, so this is
// a no-op here; the phone's controller answers the same call from its own queue.
func (b *FeedbackBridge) CancelQueued(_ context.Context, _ string) error { return nil }

// DeleteThreads removes the named finished threads (a thread an Agent still waits on stays) and reports how many went.
func (b *FeedbackBridge) DeleteThreads(ctx context.Context, ids []string) (int, error) {
	n := 0
	err := b.call(ctx, func(ctx context.Context, c *feedback.Client) (err error) {
		n, err = c.DeleteThreads(ctx, ids)
		return err
	})
	return n, err
}

// Cleanup counts (dryRun) or removes the finished threads idle for more than olderThanDays; it returns how many
// matched, so the dialog can say "Delete 12 threads" before it does.
func (b *FeedbackBridge) Cleanup(ctx context.Context, olderThanDays int, dryRun bool) (int, error) {
	n := 0
	err := b.call(ctx, func(ctx context.Context, c *feedback.Client) (err error) {
		n, err = c.Purge(ctx, olderThanDays, dryRun)
		return err
	})
	return n, err
}

// PickContext lists the answer form's picker rows for a thread: kind "files" (files and folders of its project) or
// "skills" (installed Skills), ranked for query. Names only; the broker resolves a pick to a path when answering.
func (b *FeedbackBridge) PickContext(ctx context.Context, threadID, kind, query string) ([]feedback.PickItem, error) {
	var items []feedback.PickItem
	err := b.call(ctx, func(ctx context.Context, c *feedback.Client) (err error) {
		items, err = c.Pick(ctx, threadID, kind, query)
		return err
	})
	if items == nil {
		items = []feedback.PickItem{}
	}
	return items, err
}

// Thumbnails reads the small JPEGs of an answered Ask's attached images, in attach order (history shows them next to
// the answer). A slot whose image could not be shrunk has an empty DataBase64.
func (b *FeedbackBridge) Thumbnails(ctx context.Context, askID string) ([]feedback.Attachment, error) {
	var thumbs []feedback.Attachment
	err := b.call(ctx, func(ctx context.Context, c *feedback.Client) (err error) {
		thumbs, err = c.Thumbnails(ctx, askID)
		return err
	})
	if thumbs == nil {
		thumbs = []feedback.Attachment{}
	}
	return thumbs, err
}

// SetRetention sets how many days finished threads are kept (0 = forever).
func (b *FeedbackBridge) SetRetention(ctx context.Context, days int) error {
	return b.call(ctx, func(ctx context.Context, c *feedback.Client) error { return c.SetRetention(ctx, days) })
}

// OpenProject hands a thread's project folder to Solco Git ("git") or shows
// it in Finder ("finder"). The folder comes from the broker's own record of
// the thread, never from the page.
func (b *FeedbackBridge) OpenProject(ctx context.Context, threadID, target string) error {
	var root string
	err := b.call(ctx, func(ctx context.Context, c *feedback.Client) error {
		t, err := c.Thread(ctx, threadID)
		root = t.ProjectRoot
		return err
	})
	if err != nil {
		return err
	}
	if root == "" {
		return errors.New("this thread has no project folder")
	}
	s := b.shell
	switch target {
	case "git":
		s.callOnWindow(func() { s.openInSolcoGit(root, solcogit.Changes, "") })
	case "finder":
		revealInFinder(root)
	default:
		return errors.New("unknown target")
	}
	return nil
}
