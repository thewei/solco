//go:build !darwin || !cgo

package platform

import "errors"

const SolcoBundleID = "com.whstudio.solco"

var DefaultTerminalUTIs = []string{
	"com.apple.terminal.shell-script",
	"public.shell-script",
}

func DefaultTerminalStatus() (bool, map[string]string, error) {
	return false, nil, errors.New("default terminal registration is only supported on macOS")
}

func SetDefaultTerminal() error {
	return errors.New("default terminal registration is only supported on macOS")
}
