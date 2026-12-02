package personalagent

import "strconv"

// api_c.go: the stage-C event log command.

func (a *API) events(args []string, _ []byte) (any, error) {
	if len(args) < 2 || args[0] != "list" {
		return nil, coded("invalid", "usage: assistant event list <assistantId> [--after <seq>] [--limit <n>]")
	}
	id := args[1]
	rest := args[2:]
	afterS, rest := flagValue(rest, "--after")
	limitS, _ := flagValue(rest, "--limit")
	after, _ := strconv.ParseInt(afterS, 10, 64)
	limit, _ := strconv.Atoi(limitS)
	evs, err := a.Store.Events(id, after, limit)
	return ok("events", evs), err
}
