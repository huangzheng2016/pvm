package daemon

import (
	"context"
	"fmt"
	"log"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/huangzheng2016/pvm/internal/fido2"
	"github.com/huangzheng2016/pvm/internal/vm"
)

type passkeyBridgeEntry struct {
	cancel context.CancelFunc
}

type passkeyHost struct {
	mu       sync.Mutex
	running  map[string]*passkeyBridgeEntry
	verifyMu sync.Mutex

	// Test hooks (nil in production).
	verify    fido2.UserVerifier
	isRunning func(*vm.Spec) bool
}

func (s *Server) vmIsRunningForPasskeys(spec *vm.Spec) bool {
	if s.passkeys.isRunning != nil {
		return s.passkeys.isRunning(spec)
	}
	run, err := s.instance(spec).Running()
	return err == nil && run != nil
}

func (s *Server) stopPasskeyBridge(name string) {
	s.passkeys.mu.Lock()
	entry := s.passkeys.running[name]
	delete(s.passkeys.running, name)
	s.passkeys.mu.Unlock()
	if entry != nil {
		entry.cancel()
	}
}

func (s *Server) syncPasskeyBridge(spec *vm.Spec) {
	if spec == nil || spec.Role == "gateway" || spec.GuestUID <= 0 {
		return
	}
	st, err := s.loadAppState(spec.Name)
	if err != nil || st.passkeys() != "host" || !s.vmIsRunningForPasskeys(spec) {
		s.stopPasskeyBridge(spec.Name)
		return
	}
	s.passkeys.mu.Lock()
	if s.passkeys.running[spec.Name] != nil {
		s.passkeys.mu.Unlock()
		return
	}
	if s.passkeys.running == nil {
		s.passkeys.running = make(map[string]*passkeyBridgeEntry)
	}
	ctx, cancel := context.WithCancel(context.Background())
	entry := &passkeyBridgeEntry{cancel: cancel}
	s.passkeys.running[spec.Name] = entry
	s.passkeys.mu.Unlock()

	go s.runPasskeyBridge(ctx, copySpec(spec), entry)
}

func (s *Server) runPasskeyBridge(ctx context.Context, spec *vm.Spec, entry *passkeyBridgeEntry) {
	defer func() {
		entry.cancel()
		s.passkeys.mu.Lock()
		if s.passkeys.running[spec.Name] == entry {
			delete(s.passkeys.running, spec.Name)
		}
		s.passkeys.mu.Unlock()
	}()

	vault, err := fido2.LoadOrCreateVault(s.appDir(spec.Name), spec.Name)
	if err != nil {
		log.Printf("passkeys %s: load vault failed (refusing to overwrite): %v", spec.Name, err)
		return
	}
	auth := &fido2.Authenticator{
		VM:     spec.Name,
		Vault:  vault,
		Verify: s.verifyPasskeyUser,
	}
	target := "fido:" + strconv.Itoa(spec.GuestUID)
	for ctx.Err() == nil {
		if !s.vmIsRunningForPasskeys(spec) {
			return
		}
		openCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
		sess, err := s.streamSession(openCtx, spec.Name)
		if err != nil {
			cancel()
			if !waitPasskeyRetry(ctx, 2*time.Second) {
				return
			}
			continue
		}
		str, err := sess.Open(openCtx, target)
		cancel()
		if err != nil {
			if !waitPasskeyRetry(ctx, 2*time.Second) {
				return
			}
			continue
		}
		done := make(chan struct{})
		go func() {
			select {
			case <-ctx.Done():
				str.Close()
			case <-done:
			}
		}()
		_ = fido2.ServeHID(ctx, str, auth)
		close(done)
		str.Close()
		if !waitPasskeyRetry(ctx, 2*time.Second) {
			return
		}
	}
}

func waitPasskeyRetry(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

func (s *Server) verifyPasskeyUser(ctx context.Context, req fido2.VerifyRequest) (bool, error) {
	s.passkeys.verifyMu.Lock()
	defer s.passkeys.verifyMu.Unlock()

	vctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()

	if s.passkeys.verify != nil {
		return s.passkeys.verify(vctx, req)
	}
	return hostVerifyPasskey(vctx, req)
}

func sanitizePasskeyLabel(s string, maxLen int) string {
	var b strings.Builder
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			b.WriteByte(' ')
			continue
		}
		b.WriteRune(r)
		if b.Len() >= maxLen {
			break
		}
	}
	return strings.TrimSpace(b.String())
}

func formatPasskeyPrompt(req fido2.VerifyRequest) (title, msg string) {
	vmName := sanitizePasskeyLabel(req.VM, 64)
	rp := sanitizePasskeyLabel(req.RPID, 128)
	account := sanitizePasskeyLabel(req.Account, 128)
	verb := "sign in with a passkey"
	if req.Action == "create" {
		verb = "create a passkey"
	}
	title = fmt.Sprintf("PVM Passkey [%s]", vmName)
	if account != "" {
		msg = fmt.Sprintf("[%s] wants to %s for %s (%s).", vmName, verb, rp, account)
	} else {
		msg = fmt.Sprintf("[%s] wants to %s for %s.", vmName, verb, rp)
	}
	return title, msg
}
