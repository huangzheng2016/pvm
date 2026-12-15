//go:build desktop && !windows

package main

import (
	"bytes"
	"encoding/binary"
	"reflect"
	"testing"
)

func TestShellAndDesktopEntrySplit(t *testing.T) {
	args := formatLaunchArgs([]string{"--launch", `dev1/cmd:sh -c 'echo "hi"'`})
	words, err := shellSplit(args)
	if err != nil || len(words) != 2 || words[1] != `dev1/cmd:sh -c 'echo "hi"'` {
		t.Fatalf("shellSplit(%q) = %q, %v", args, words, err)
	}
	quoted := desktopEntryQuote("/opt/PVM Desktop/pvm-desktop") + " " + desktopEntryQuote(words[0]) + " " + desktopEntryQuote(words[1])
	back, err := desktopEntrySplit(quoted)
	if err != nil || !reflect.DeepEqual(back, []string{"/opt/PVM Desktop/pvm-desktop", "--launch", `dev1/cmd:sh -c 'echo "hi"'`}) {
		t.Fatalf("desktopEntrySplit(%q) = %q, %v", quoted, back, err)
	}
	if got := formatLaunchArgs(back[1:]); got != args {
		t.Fatalf("round trip = %q, want %q", got, args)
	}
}

func testPNGBytes(w uint32) []byte {
	var b bytes.Buffer
	b.WriteString("\x89PNG\r\n\x1a\n\x00\x00\x00\x0dIHDR")
	binary.Write(&b, binary.BigEndian, [2]uint32{w, w})
	b.WriteString("payload")
	return b.Bytes()
}
