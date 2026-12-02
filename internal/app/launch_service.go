package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/thewei/solco/internal/agent"
	"github.com/thewei/solco/internal/conversation"
	"github.com/thewei/solco/internal/herdr"
	"github.com/thewei/solco/internal/history"
	"github.com/thewei/solco/internal/settings"
)

// LaunchService binds the Agent-runtime transactions to the verified Herdr
// transport adapter. Herdr stays the sole runtime authority; the service
// only drives the schema-verified protocol methods. The New Task launch
// path was removed on 2026-10-07 (the page is gone); what remains serves
// chat follow-ups and history continuation.
type LaunchService struct {
	manager  *herdr.Manager
	registry *agent.LaunchRegistry
	// reservations is the per-Conversation reservation coordinator the
	// follow-up delivery worker takes (0.6 §11).
	reservations *conversation.Reservations
	// queue is the one-follow-up-per-conversation queue; the worker owns
	// its Delivering→Delivered/DeliveryUncertain state machine.
	queue      *conversation.FollowUpQueue
	queueWake  chan struct{}
	workerMu   sync.Mutex
	workerStop context.CancelFunc
	// ledgerPath owns the durable delivery ledger (0.6 §9.3): attached via
	// AttachLedgerPath, persisted on every queue mutation.
	ledgerMu   sync.Mutex
	ledgerPath string

	// agentGate is the Settings → Agents toggle source; the launch gate
	// reads it per call so a toggle flip lands without a restart.
	agentGate func() settings.AgentsSettings

	// sessions is the shared new-session starter (session_launch.go).
	sessionsOnce sync.Once
	sessions     *SessionStarter
}

func NewLaunchService(manager *herdr.Manager) *LaunchService {
	return &LaunchService{
		manager:      manager,
		registry:     agent.NewLaunchRegistry(),
		reservations: conversation.NewReservations(),
		queue:        conversation.NewFollowUpQueue(),
		queueWake:    make(chan struct{}, 1),
	}
}

// Registry is the idempotency seam every launch goes through.
func (s *LaunchService) Registry() *agent.LaunchRegistry { return s.registry }

// AttachAgentGate wires the Settings → Agents toggle source; production
// binds SettingsService.Current. A nil gate (tests) leaves every
// launchable agent enabled.
func (s *LaunchService) AttachAgentGate(fn func() settings.AgentsSettings) {
	s.agentGate = fn
}

// AgentEnabled reports the launch toggle for one agent: the toggle only
// records opt-outs, so an unset gate (and an absent key) is enabled.
func (s *LaunchService) AgentEnabled(id history.AgentID) bool {
	return s.agentEnabled(id)
}

func (s *LaunchService) agentEnabled(id history.AgentID) bool {
	if s.agentGate == nil {
		return true
	}
	return s.agentGate().IsEnabled(string(id))
}

// Queue exposes the follow-up queue for projection/cancel surfaces.
func (s *LaunchService) Queue() *conversation.FollowUpQueue { return s.queue }

// AttachLedgerPath makes the delivery ledger durable across restarts (0.6
// §9.3): the existing file loads immediately (a crash mid-delivery restores
// its item as DeliveryUncertain — the outcome is genuinely unknown, never
// guessed), and every subsequent ledger mutation persists atomically.
// Idempotent; the path wins over any previously attached ledger.
func (s *LaunchService) AttachLedgerPath(path string) {
	if path == "" {
		return
	}
	s.ledgerMu.Lock()
	defer s.ledgerMu.Unlock()
	if s.ledgerPath == path {
		return
	}
	s.ledgerPath = path
	s.loadLedger(path)
	s.queue.SetOnChanged(func() { s.persistLedger() })
}

// ledgerFileName is the ledger file inside the MyGo user-data directory.
const ledgerFileName = "follow-up-ledger.json"

func (s *LaunchService) loadLedger(path string) {
	data, err := os.ReadFile(path)
	if err != nil {
		return
	}
	var file struct {
		Items []conversation.QueueItem `json:"items"`
	}
	if json.Unmarshal(data, &file) != nil {
		return
	}
	// A crash mid-delivery leaves the outcome unknown: the honest restart
	// state is the uncertainty tombstone, never a silent resend.
	for i := range file.Items {
		if file.Items[i].State == conversation.Delivering {
			file.Items[i].State = conversation.DeliveryUncertain
			file.Items[i].Detail = "delivery outcome unknown across restart — inspect before retry"
		}
	}
	s.queue.Restore(file.Items)
	if len(file.Items) > 0 {
		select {
		case s.queueWake <- struct{}{}:
		default:
		}
	}
}

func (s *LaunchService) persistLedger() {
	s.ledgerMu.Lock()
	defer s.ledgerMu.Unlock()
	path := s.ledgerPath
	if path == "" {
		return
	}
	items := s.queue.Snapshot()
	data, err := json.MarshalIndent(struct {
		Items []conversation.QueueItem `json:"items"`
	}{Items: items}, "", "  ")
	if err != nil {
		return
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return
	}
	tmp, err := os.CreateTemp(dir, "."+filepath.Base(path)+".tmp-*")
	if err != nil {
		return
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return
	}
	if err := tmp.Close(); err != nil {
		return
	}
	if err := os.Rename(tmpPath, path); err == nil {
		cleanup = false
	}
}

// EnqueueFollowUp accepts one queued follow-up and wakes the worker.
func (s *LaunchService) EnqueueFollowUp(item conversation.QueueItem) error {
	if err := s.queue.Enqueue(item); err != nil {
		return err
	}
	select {
	case s.queueWake <- struct{}{}:
	default:
	}
	return nil
}

// StartFollowUpWorker starts the background delivery loop (idempotent).
func (s *LaunchService) StartFollowUpWorker() {
	s.workerMu.Lock()
	defer s.workerMu.Unlock()
	if s.workerStop != nil {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	s.workerStop = cancel
	worker := conversation.NewDeliveryWorker(s.queue, &herdrDeliveryTransport{manager: s.manager}, s.reservations, s.queueWake)
	go worker.Run(ctx)
}

// StopFollowUpWorker stops the background delivery loop (idempotent).
func (s *LaunchService) StopFollowUpWorker() {
	s.workerMu.Lock()
	defer s.workerMu.Unlock()
	if s.workerStop != nil {
		s.workerStop()
		s.workerStop = nil
	}
}

// herdrDeliveryTransport binds the §11.3 pipeline to the verified Herdr
// methods: exact-target wait, typed session fingerprint, one semantic
// prompt, and the typed uncertainty of the prompt transaction.
type herdrDeliveryTransport struct {
	manager *herdr.Manager
}

// deliveryWaitTimeout bounds the exact-target wait; a timeout retains the
// queue (§11.4) for a later wake.
const deliveryWaitTimeoutMS int64 = 60_000

func (t *herdrDeliveryTransport) WaitTurnBoundary(ctx context.Context, item conversation.QueueItem) error {
	if t.manager == nil {
		return errors.New("herdr transport unavailable")
	}
	return t.manager.WaitAgentState(ctx, item.Instance, item.AgentPaneID, []string{"idle", "done"}, deliveryWaitTimeoutMS)
}

func (t *herdrDeliveryTransport) OccupantFingerprint(ctx context.Context, item conversation.QueueItem) (string, error) {
	if t.manager == nil {
		return "", errors.New("herdr transport unavailable")
	}
	info, err := t.manager.AgentByPane(ctx, item.Instance, item.AgentPaneID)
	if err != nil {
		return "", err
	}
	if info == nil || info.AgentSession == nil {
		return "", nil
	}
	provider := info.AgentSession.Agent
	providerID, ok := history.ParseAgentID(provider)
	if !ok {
		return "", nil
	}
	return conversation.SessionIdentity{
		Provider: string(providerID),
		Kind:     info.AgentSession.Kind,
		Source:   info.AgentSession.Source,
		Value:    info.AgentSession.Value,
	}.Fingerprint(), nil
}

func (t *herdrDeliveryTransport) Deliver(ctx context.Context, item conversation.QueueItem) error {
	if t.manager == nil {
		return errors.New("herdr transport unavailable")
	}
	return t.manager.PromptAgent(ctx, item.Instance, item.AgentPaneID, item.Text)
}

func (t *herdrDeliveryTransport) IsUncertain(err error) bool {
	var uncertain *herdr.DeliveryUncertainError
	return errors.As(err, &uncertain)
}

// PromptLiveAgent submits one semantic prompt to a live agent pane through
// the verified agent.prompt transport. Delivery uncertainty is typed by the
// transport and must be surfaced, never auto-retried.
func (s *LaunchService) PromptLiveAgent(ctx context.Context, session, paneID, text string) error {
	return s.manager.PromptAgent(ctx, session, paneID, text)
}

// RuntimeFor returns the session-bound launch runtime. The session is bound
// at click time so a workspace switch between form fill and submit cannot
// retarget the launch.
func (s *LaunchService) RuntimeFor(session string) agent.LaunchRuntime {
	return &herdrLaunchRuntime{manager: s.manager, session: session}
}

// Preparer is the transaction's project preparation seam. 0.4 validates the
// target directory and explicitly refuses branch worktree preparation
// (unsupported rather than guessed).
type Preparer struct{}

func (Preparer) Prepare(ctx context.Context, projectPath, branch string) (string, error) {
	if branch != "" {
		return "", fmt.Errorf("branch worktree preparation is not supported in this build")
	}
	info, err := os.Stat(projectPath)
	if err != nil {
		return "", fmt.Errorf("project path %s: %w", projectPath, err)
	}
	if !info.IsDir() {
		return "", fmt.Errorf("project path %s is not a directory", projectPath)
	}
	return projectPath, nil
}

// herdrLaunchRuntime implements agent.LaunchRuntime over the verified
// transport for one session.
type herdrLaunchRuntime struct {
	manager *herdr.Manager
	session string
}

func (r *herdrLaunchRuntime) CreateTabWithoutFocus(ctx context.Context, workspaceID, cwd string) (agent.TabCreated, error) {
	tabID, paneID, err := r.manager.CreateTabWithoutFocus(ctx, r.session, workspaceID, cwd)
	if err != nil {
		return agent.TabCreated{}, err
	}
	return agent.TabCreated{TabID: tabID, PaneID: paneID}, nil
}

func (r *herdrLaunchRuntime) CreateWorkspaceWithoutFocus(ctx context.Context, cwd string) (agent.WorkspaceCreated, error) {
	workspaceID, tabID, paneID, err := r.manager.CreateWorkspaceWithoutFocus(ctx, r.session, cwd)
	if err != nil {
		return agent.WorkspaceCreated{}, err
	}
	return agent.WorkspaceCreated{WorkspaceID: workspaceID, Tab: agent.TabCreated{TabID: tabID, PaneID: paneID}}, nil
}

func (r *herdrLaunchRuntime) WorkspaceIDForPath(ctx context.Context, projectPath string) (string, error) {
	projection, err := r.manager.Projection(r.session)
	if err != nil {
		return "", err
	}
	for _, project := range projection.Projects {
		if herdr.IsOrphanProjectID(project.ID) {
			continue
		}
		if sameFolderPath(project.CWD, projectPath) {
			return project.ID, nil
		}
	}
	return "", nil
}

func sameFolderPath(a, b string) bool {
	a, b = strings.TrimSpace(a), strings.TrimSpace(b)
	if a == "" || b == "" {
		return false
	}
	ca, cb := filepath.Clean(a), filepath.Clean(b)
	if ca == cb {
		return true
	}
	ra, errA := filepath.EvalSymlinks(ca)
	rb, errB := filepath.EvalSymlinks(cb)
	return errA == nil && errB == nil && ra == rb
}

func (r *herdrLaunchRuntime) WaitShellReady(ctx context.Context, paneID string, timeoutMS int64) error {
	deadline := time.Now().Add(time.Duration(timeoutMS) * time.Millisecond)
	for {
		ready, err := r.manager.ShellSettled(ctx, r.session, paneID)
		if err != nil {
			return err
		}
		if ready {
			return nil
		}
		if !time.Now().Before(deadline) {
			return fmt.Errorf("pane %s shell did not become interactive in %dms", paneID, timeoutMS)
		}
		sleepContext(ctx, 150*time.Millisecond)
	}
}

func (r *herdrLaunchRuntime) StartAgent(ctx context.Context, params agent.AgentStartParams) error {
	_, err := r.manager.StartAgent(ctx, r.session, herdr.AgentStartParams{
		Name:      params.Name,
		Kind:      params.Kind,
		PaneID:    params.PaneID,
		Args:      params.Args,
		TimeoutMS: params.TimeoutMS,
	})
	return err
}

func (r *herdrLaunchRuntime) ErrorIsUncertain(err error) bool {
	var uncertain *herdr.DeliveryUncertainError
	return errors.As(err, &uncertain)
}

func (r *herdrLaunchRuntime) WaitAgentIdle(ctx context.Context, paneID string, timeoutMS int64) error {
	// Unfocused tabs settle from startup spinners into "done" instead of "idle",
	// and blocked prompts (e.g. folder trust) must surface to blockedOnHuman
	// instead of burning the 60s readiness timeout.
	return r.manager.WaitAgentState(ctx, r.session, paneID, []string{"idle", "done", "blocked"}, timeoutMS)
}

func (r *herdrLaunchRuntime) AgentByPane(ctx context.Context, paneID string) (*agent.StartedAgent, error) {
	info, err := r.manager.AgentByPane(ctx, r.session, paneID)
	if err != nil {
		return nil, err
	}
	if info == nil {
		return nil, nil
	}
	started := &agent.StartedAgent{
		PaneID:           info.PaneID,
		Agent:            kindOfHerdrAgent(info),
		InteractiveReady: info.InteractiveReady,
		Status:           info.AgentStatus,
		Revision:         info.Revision,
	}
	if info.AgentSession != nil {
		started.AgentSession = info.AgentSession.Agent
	}
	return started, nil
}

// kindOfHerdrAgent resolves the Herdr agent kind for the identity gate: the
// typed session's provider when present, else the Herdr display-agent field.
// The exact kind mapping is pinned by the transport contract tests.
func kindOfHerdrAgent(info *herdr.AgentInfo) string {
	if info.AgentSession != nil && info.AgentSession.Agent != "" {
		return info.AgentSession.Agent
	}
	if info.Agent != nil {
		return *info.Agent
	}
	return ""
}

func (r *herdrLaunchRuntime) SendAgentKeys(ctx context.Context, paneID string, keys []string) error {
	return r.manager.SendAgentKeys(ctx, r.session, paneID, keys)
}

func (r *herdrLaunchRuntime) PromptAgentOnce(ctx context.Context, paneID string, text string) error {
	return r.manager.PromptAgent(ctx, r.session, paneID, text)
}

func (r *herdrLaunchRuntime) RenameTab(ctx context.Context, tabID, label string) error {
	_, err := r.manager.RenameTab(r.session, tabID, label)
	return err
}

func (r *herdrLaunchRuntime) RenamePane(ctx context.Context, paneID, label string) error {
	_, err := r.manager.RenamePane(r.session, paneID, label)
	return err
}

func (r *herdrLaunchRuntime) CloseTab(ctx context.Context, tabID string) error {
	_, err := r.manager.CloseTab(r.session, tabID)
	return err
}

func sleepContext(ctx context.Context, d time.Duration) {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-timer.C:
	case <-ctx.Done():
	}
}

// HistoryContinuationDeps carry the read-only history access the
// continuation executor needs to build a ContextTransfer briefing from the
// original session. The opener closure is the HistoryService bounded window
// read.
type HistoryContinuationDeps struct {
	// OpenWindow reads a bounded transcript window of the source session
	// from its original file.
	OpenWindow func(ctx context.Context, source history.SessionFileRef) (history.TranscriptWindow, error)
	// Limits bound the briefing; zero selects defaults.
	Limits *agent.TransferBriefingLimits
}

// ExecuteHistoryContinuation executes one planned continuation. For
// ContextTransfer it reads the source window from the original session
// file, builds the bounded briefing, and launches through the canonical
// transaction with exactly one initial prompt.
func (s *LaunchService) ExecuteHistoryContinuation(ctx context.Context, session string, plan agent.ContinuationPlan, instruction string, deps HistoryContinuationDeps) (agent.ContinuationOutcome, error) {
	if resolved, err := filepath.EvalSymlinks(plan.Session.ProjectPath); err == nil {
		plan.Session.ProjectPath = resolved
	} else if cleaned := filepath.Clean(plan.Session.ProjectPath); cleaned != "." && cleaned != "" {
		plan.Session.ProjectPath = cleaned
	}
	instructionField := agent.ContinuationInstruction{Instruction: instruction}
	// The toggle gates starting new Agent work; an already-live pane is
	// only located, never started, so it passes.
	if plan.Strategy == agent.StrategyNativeResume || plan.Strategy == agent.StrategyContextTransfer {
		if !s.agentEnabled(plan.Target) {
			return agent.ContinuationOutcome{}, fmt.Errorf("%s is turned off in Settings → Agents", plan.Target.DisplayName())
		}
	}
	if plan.Strategy == agent.StrategyContextTransfer {
		if deps.OpenWindow == nil {
			return agent.ContinuationOutcome{}, errors.New("context transfer requires a history window source")
		}
		source := history.SessionFileRef{
			Agent:     plan.Session.Agent,
			NativeID:  plan.Session.ID,
			FilePath:  plan.Session.FilePath,
			MtimeMS:   0,
			SizeBytes: 0,
		}
		window, err := deps.OpenWindow(ctx, source)
		if err != nil {
			return agent.ContinuationOutcome{}, fmt.Errorf("read transfer source: %w", err)
		}
		limits := agent.DefaultTransferBriefingLimits()
		if deps.Limits != nil {
			limits = *deps.Limits
		}
		instructionField.Briefing = agent.BuildTransferBriefing(plan.Session, plan.Target, window.Messages, limits)
	}
	return s.executeContinuationAttemptFor(ctx, session, s.RuntimeFor(session), plan, instructionField)
}

// continuationAttemptKey is the registry key for one continuation intent:
// qualified by Herdr instance, strategy, target provider, normalized project
// path and session id, so concurrent handoffs of the same session to
// different providers or instances never collide; the live-pane variant also
// pins the pane.
func continuationAttemptKey(session string, plan agent.ContinuationPlan) string {
	project := strings.TrimSpace(plan.Session.ProjectPath)
	if project != "" {
		if cleaned := filepath.Clean(project); cleaned != "." {
			project = cleaned
		}
	}
	if plan.Strategy == agent.StrategyAlreadyLive {
		return "continuation:live:" + session + ":" + plan.Session.ID + ":" + plan.PaneID
	}
	return "continuation:" + string(plan.Strategy) + ":" + session + ":" + string(plan.Target) + ":" + project + ":" + plan.Session.ID
}

// executeContinuationAttempt routes one continuation through the launch
// registry (F149): the UI's continuing flag stays the first gate, the
// registry is the service-level one — concurrent duplicates of the same
// intent execute the transaction exactly once, while a deliberate retry
// (after success or failure) always runs again.
func (s *LaunchService) executeContinuationAttempt(ctx context.Context, runtime agent.LaunchRuntime, plan agent.ContinuationPlan, instruction agent.ContinuationInstruction) (agent.ContinuationOutcome, error) {
	return s.executeContinuationAttemptFor(ctx, "", runtime, plan, instruction)
}

func (s *LaunchService) executeContinuationAttemptFor(ctx context.Context, session string, runtime agent.LaunchRuntime, plan agent.ContinuationPlan, instruction agent.ContinuationInstruction) (agent.ContinuationOutcome, error) {
	if s.registry == nil {
		return agent.ExecuteContinuation(ctx, runtime, Preparer{}, plan, instruction)
	}
	record, err := s.registry.SubmitAttempt(ctx, continuationAttemptKey(session, plan), func(ctx context.Context) (agent.LaunchOutcomeRecord, error) {
		outcome, err := agent.ExecuteContinuation(ctx, runtime, Preparer{}, plan, instruction)
		if err != nil {
			return agent.LaunchOutcomeRecord{}, err
		}
		return agent.LaunchOutcomeRecord{Launched: !outcome.ReusedLive, AgentKey: outcome.PaneID, TabID: outcome.TabID}, nil
	})
	if err != nil {
		return agent.ContinuationOutcome{}, err
	}
	// Mirror ExecuteContinuation's own shapes: AlreadyLive reports
	// ReusedLive without a strategy, launched continuations carry theirs.
	outcome := agent.ContinuationOutcome{ReusedLive: !record.Launched, PaneID: record.AgentKey, TabID: record.TabID}
	if !outcome.ReusedLive {
		outcome.Strategy = plan.Strategy
	}
	return outcome, nil
}
