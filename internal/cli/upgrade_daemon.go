package cli

import "fmt"

func prepareDaemonForRuntimeChange(goos string, daemonRunning, noRestart bool, stop func() int) error {
	if goos != "windows" || !daemonRunning || noRestart {
		return nil
	}
	if stop() != 0 {
		return fmt.Errorf("could not stop the daemon before replacing pvm; nothing was replaced; retry the command, or start it again with `pvm daemon start`")
	}
	return nil
}
