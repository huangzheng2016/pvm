package cli

import "testing"

func TestExitAgentIsRemoved(t *testing.T) {
	for _, args := range [][]string{nil, {"install"}, {"--listen", ":18443", "--token-file", "/etc/pvm-exit/token"}} {
		if code := CmdExitAgent(args); code == 0 {
			t.Fatalf("pvm exit-agent %v must fail", args)
		}
	}
}
