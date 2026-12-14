package daemon

import (
	"bufio"
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/huangzheng2016/pvm/internal/paths"
)

func TestSplitExecStdin(t *testing.T) {
	req, stdin, err := splitExecStdin(strings.NewReader(`{"cmd":["cat"]}` + "\nhello\n"))
	if err != nil || len(req.Cmd) != 1 || req.Cmd[0] != "cat" {
		t.Fatalf("got %+v, %v", req, err)
	}
	if b, _ := io.ReadAll(stdin); string(b) != "hello\n" {
		t.Fatalf("stdin = %q, want the bytes after the JSON line", b)
	}
	_, stdin, _ = splitExecStdin(strings.NewReader(`{"cmd":["true"]}` + "\n"))
	if b, _ := io.ReadAll(stdin); len(b) != 0 {
		t.Fatalf("empty stdin = %q", b)
	}
	if _, _, err := splitExecStdin(strings.NewReader(`{"cmd":["cat"],"stdin_b64":"aGk="}` + "\n")); err == nil {
		t.Fatal("stdin_b64 with a streamed stdin must be refused")
	}

	// The request must be usable while stdin sends nothing.
	pr, pw := io.Pipe()
	defer pw.Close()
	done := make(chan error, 1)
	go func() {
		_, _, err := splitExecStdin(io.MultiReader(strings.NewReader(`{"cmd":["true"]}`+"\n"), pr))
		done <- err
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("splitExecStdin waited for stdin")
	}
}

// Over real HTTP/1, the response starts while the caller's stdin is open
// and silent, and stdin sent later still reaches the handler.
func TestPostStreamWithIsFullDuplex(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1/vms/{name}/exec/stdin", func(w http.ResponseWriter, r *http.Request) {
		if err := http.NewResponseController(w).EnableFullDuplex(); err != nil {
			t.Error(err)
			return
		}
		_, stdin, err := splitExecStdin(r.Body)
		if err != nil {
			t.Error(err)
			return
		}
		io.WriteString(w, "started\n")
		http.NewResponseController(w).Flush()
		b, _ := io.ReadAll(stdin)
		io.WriteString(w, "stdin="+string(b)+"\n")
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	addr := strings.TrimPrefix(srv.URL, "http://")
	c := &Client{P: paths.New(t.TempDir()), http: &http.Client{Transport: &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "tcp", addr)
		},
	}}}

	pr, pw := io.Pipe()
	type result struct {
		resp *http.Response
		err  error
	}
	got := make(chan result, 1)
	go func() {
		resp, err := c.PostStreamWith("/v1/vms/dev1/exec/stdin", map[string]any{"cmd": []string{"cat"}}, pr)
		got <- result{resp, err}
	}()
	var res result
	select {
	case res = <-got:
	case <-time.After(10 * time.Second):
		t.Fatal("the response waited for stdin to end")
	}
	if res.err != nil {
		t.Fatal(res.err)
	}
	defer res.resp.Body.Close()
	br := bufio.NewReader(res.resp.Body)
	if line, err := br.ReadString('\n'); err != nil || line != "started\n" {
		t.Fatalf("first line %q, %v", line, err)
	}
	io.WriteString(pw, "abc")
	pw.Close()
	if line, err := br.ReadString('\n'); err != nil || line != "stdin=abc\n" {
		t.Fatalf("second line %q, %v", line, err)
	}
}
