package herdr

import (
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
	"strings"
	"time"
)

// Saved SSH machines are Herdr's own remote-connection machinery: one profile
// pins one device (SSH target) to one explicit remote Herdr session. This
// file only drives the installed `herdr machine` CLI — profiles are stored in
// Herdr's client state and are never mirrored into a Solco-side registry.

// Machine is one saved Herdr SSH machine profile. ID is Herdr's opaque
// profile id and is the only handle this client ever targets (`--machine
// <label-or-id>`); labels are display-only and may be non-unique.
type Machine struct {
	ID      string `json:"id"`
	Label   string `json:"label"`
	Target  string `json:"target"`
	Session string `json:"session"`
	Enabled bool   `json:"enabled"`
}

// MachineState is the latest `herdr machine status` verdict for one profile.
// Reachable means the remote Herdr server answered during that fresh check,
// not that any open client is connected. Attention means the check failed in
// a way that needs user action (auth, changed host key, unreachable host).
// Status is Herdr's own lowercase verdict word ("reachable", "auth required",
// "error", …) and Message its detail; the zero value means no verdict yet.
type MachineState struct {
	Reachable bool
	Attention bool
	Status    string
	Message   string
}

// ListMachines returns the saved SSH machine profiles from the Herdr CLI.
// The read is local (no SSH), so it is cheap enough for menu builds.
func (m *Manager) ListMachines() ([]Machine, error) {
	cli, err := resolveCLI()
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), herdrListTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, cli, "machine", "list", "--json")
	cmd.Stdin = nil
	out, err := cmd.Output()
	if ctx.Err() != nil {
		return nil, fmt.Errorf("herdr machine list timed out after %s: %w", herdrListTimeout, ctx.Err())
	}
	if err != nil {
		var exit *exec.ExitError
		if ok := asExitError(err, &exit); ok {
			return nil, fmt.Errorf("herdr machine list: %s", strings.TrimSpace(string(exit.Stderr)))
		}
		return nil, fmt.Errorf("herdr machine list: %w", err)
	}
	machines := decodeMachineList(out)
	m.machineMu.Lock()
	m.machineCache = machines
	m.machineCacheAt = time.Now()
	m.machineMu.Unlock()
	return machines, nil
}

// MachineStates runs one fresh non-interactive availability check for all
// saved machines and keys the verdicts by profile ID. The SSH round trip is
// slow (seconds); callers run it in the background and cache the result.
func (m *Manager) MachineStates() (map[string]MachineState, error) {
	return m.machineStatus("")
}

// MachineStatus re-checks one saved machine (the "Check Again" action) without
// paying for the others.
func (m *Manager) MachineStatus(id string) (MachineState, error) {
	states, err := m.machineStatus(id)
	if err != nil {
		return MachineState{}, err
	}
	state, ok := states[id]
	if !ok {
		return MachineState{}, fmt.Errorf("herdr machine status returned no verdict for %s", id)
	}
	return state, nil
}

func (m *Manager) machineStatus(id string) (map[string]MachineState, error) {
	cli, err := resolveCLI()
	if err != nil {
		return nil, err
	}
	args := []string{"machine", "status"}
	if id != "" {
		args = append(args, id)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, cli, append(args, "--json")...)
	cmd.Stdin = nil
	out, err := cmd.Output()
	if err != nil {
		// `machine status` exits 1 while any profile is in error, yet still
		// prints every verdict on stdout: one dead device must not hide the
		// verdicts of the others.
		if states := decodeMachineStates(out); len(states) > 0 {
			return states, nil
		}
		var exit *exec.ExitError
		if ok := asExitError(err, &exit); ok {
			return nil, fmt.Errorf("herdr machine status: %s", strings.TrimSpace(string(exit.Stderr)))
		}
		return nil, fmt.Errorf("herdr machine status: %w", err)
	}
	return decodeMachineStates(out), nil
}

// RemoveMachine forgets one saved profile. Only that machine disconnects from
// the client; the remote session and its panes keep running.
func (m *Manager) RemoveMachine(id string) error {
	return m.runMachineCommand("remove", id)
}

// EnableMachine / DisableMachine switch a saved profile on or off without
// forgetting it. Herdr's enable/disable take the profile ID (unlike status and
// reconnect, which also accept the label).
func (m *Manager) EnableMachine(id string) error  { return m.runMachineCommand("enable", id) }
func (m *Manager) DisableMachine(id string) error { return m.runMachineCommand("disable", id) }

// RenameMachine changes a profile's display label without reconnecting.
func (m *Manager) RenameMachine(id, label string) error {
	label = strings.TrimSpace(label)
	if label == "" {
		return fmt.Errorf("machine name is required")
	}
	return m.runMachineCommand("rename", id, "--label", label)
}

func (m *Manager) runMachineCommand(command string, args ...string) error {
	cli, err := resolveCLI()
	if err != nil {
		return err
	}
	argv := append([]string{"machine", command}, args...)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, cli, argv...)
	cmd.Env = runtimeEnv("")
	output, err := cmd.CombinedOutput()
	if err != nil {
		message := strings.TrimSpace(string(output))
		if message == "" {
			message = err.Error()
		}
		return fmt.Errorf("herdr machine %s: %s", command, message)
	}
	return nil
}

// ListAllInstances enumerates the local Herdr sessions plus one instance per
// saved machine profile. Machine entries never fail the enumeration: if the
// machine CLI read fails, the local list still comes back.
func (m *Manager) ListAllInstances() ([]Instance, error) {
	instances, err := m.ListInstances()
	if err != nil {
		// No Herdr TUI (or its CLI failed) must not hide a running core.
		if core, ok := coreInstance(); ok {
			return []Instance{core}, nil
		}
		return nil, err
	}
	// A running herdr-core joins as one more instance (2026-11-14 decision);
	// it is found by dialing its socket, never by starting it.
	if core, ok := coreInstance(); ok {
		instances = append(instances, core)
	}
	machines, err := m.ListMachines()
	if err != nil {
		return instances, nil
	}
	for _, machine := range machines {
		machine := machine
		display := machine.Label
		if display == "" {
			display = machine.Target
		}
		instances = append(instances, Instance{
			Name:        MachineInstanceKey(machine.ID),
			DisplayName: display,
			Machine:     &machine,
		})
	}
	return instances, nil
}

func (m *Manager) machineByID(id string) (Machine, error) {
	machineMuTTL := 5 * time.Second
	m.machineMu.Lock()
	cached := m.machineCache
	fresh := time.Since(m.machineCacheAt) < machineMuTTL
	m.machineMu.Unlock()
	if !fresh {
		machines, err := m.ListMachines()
		if err != nil {
			return Machine{}, err
		}
		cached = machines
		m.machineMu.Lock()
		m.machineCache = machines
		m.machineCacheAt = time.Now()
		m.machineMu.Unlock()
	}
	for _, machine := range cached {
		if machine.ID == id {
			return machine, nil
		}
	}
	return Machine{}, fmt.Errorf("remote machine profile %q is no longer saved in Herdr; re-add it from the device switcher", id)
}

// decodeMachineList parses `herdr machine list --json`. The exact wire shape
// is not a published contract, so the decoder accepts the plausible shapes
// (a bare array, or an object wrapping one under "machines"/"profiles") and
// tolerates alias field names. Missing enabled flags default to enabled.
func decodeMachineList(out []byte) []Machine {
	machines := make([]Machine, 0)
	for _, doc := range decodeMachineDocuments(out) {
		id := machineString(doc, "id", "profile_id", "machine_id")
		if id == "" {
			continue
		}
		machine := Machine{
			ID:      id,
			Label:   machineString(doc, "label", "name", "display_label"),
			Target:  machineString(doc, "target", "ssh_target", "host"),
			Session: machineString(doc, "session", "remote_session"),
			Enabled: true,
		}
		if enabled, ok := machineBool(doc, "enabled"); ok {
			machine.Enabled = enabled
		} else if disabled, ok := machineBool(doc, "disabled"); ok {
			machine.Enabled = !disabled
		}
		if machine.Label == "" {
			machine.Label = machine.Target
		}
		machines = append(machines, machine)
	}
	return machines
}

// decodeMachineStates parses `herdr machine status --json` into per-profile
// verdicts, applying the same lenient shape/alias handling as the list
// decoder. A document with no recognizable reachability fact decodes to the
// zero state (unknown), never to a false "unreachable".
func decodeMachineStates(out []byte) map[string]MachineState {
	states := make(map[string]MachineState)
	for _, doc := range decodeMachineDocuments(out) {
		id := machineString(doc, "id", "profile_id", "machine_id")
		if id == "" {
			continue
		}
		state := MachineState{Message: machineString(doc, "error", "message", "last_error", "detail")}
		if reachable, ok := machineBool(doc, "reachable", "ok", "online"); ok {
			state.Reachable = reachable
		}
		status := strings.ToLower(machineString(doc, "state", "status"))
		state.Status = status
		switch {
		case status != "":
			switch {
			case strings.Contains(status, "unreach"):
				state.Attention = true
			case strings.Contains(status, "reach") || strings.Contains(status, "ok"):
				state.Reachable = true
			case strings.Contains(status, "attention") || strings.Contains(status, "auth") ||
				strings.Contains(status, "error") || strings.Contains(status, "unavailable"):
				state.Attention = true
			}
		case state.Message != "":
			state.Attention = true
		}
		states[id] = state
	}
	return states
}

// decodeMachineDocuments returns the per-machine JSON objects from a machine
// CLI response: either a top-level array or an object wrapping the array in
// "machines" or "profiles". Anything else decodes to no documents.
func decodeMachineDocuments(out []byte) []map[string]any {
	var value any
	if err := json.Unmarshal(out, &value); err != nil {
		return nil
	}
	docs, ok := value.([]any)
	if !ok {
		object, ok := value.(map[string]any)
		if !ok {
			return nil
		}
		for _, key := range []string{"machines", "profiles"} {
			wrapped, ok := object[key].([]any)
			if ok {
				docs = wrapped
				break
			}
		}
		if docs == nil {
			return nil
		}
	}
	result := make([]map[string]any, 0, len(docs))
	for _, doc := range docs {
		if object, ok := doc.(map[string]any); ok {
			result = append(result, object)
		}
	}
	return result
}

func machineString(doc map[string]any, keys ...string) string {
	for _, key := range keys {
		if text, ok := doc[key].(string); ok && strings.TrimSpace(text) != "" {
			return strings.TrimSpace(text)
		}
	}
	return ""
}

func machineBool(doc map[string]any, keys ...string) (bool, bool) {
	for _, key := range keys {
		if value, ok := doc[key].(bool); ok {
			return value, true
		}
	}
	return false, false
}

// shellQuote single-quotes a value for the generated zsh script.
func shellQuote(value string) string {
	return "'" + strings.ReplaceAll(value, "'", `'\''`) + "'"
}

// asExitError is errors.As restricted to *exec.ExitError, kept as a tiny
// helper so callers stay flat.
func asExitError(err error, target **exec.ExitError) bool {
	for err != nil {
		if exit, ok := err.(*exec.ExitError); ok {
			*target = exit
			return true
		}
		unwrapper, ok := err.(interface{ Unwrap() error })
		if !ok {
			return false
		}
		err = unwrapper.Unwrap()
	}
	return false
}

// guardLocalInstance rejects instance-level operations that only make sense
// on this machine's Herdr CLI. Remote instances are pinned to their machine
// profile; their session lifecycle is managed on the remote device.
func guardLocalInstance(key, action string) error {
	if ParseRef(key).IsRemote() {
		return fmt.Errorf("%s works on this machine's sessions only; the remote session is managed by its machine profile", action)
	}
	return nil
}
