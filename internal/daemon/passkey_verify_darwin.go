//go:build darwin

package daemon

import (
	"context"
	"os"
	"os/exec"

	"github.com/huangzheng2016/pvm/internal/fido2"
)

const darwinPasskeyVerifyJXA = `
ObjC.import('Foundation');
ObjC.import('LocalAuthentication');
ObjC.import('stdlib');

var env = $.NSProcessInfo.processInfo.environment;
var title = ObjC.unwrap(env.objectForKey('PVM_PK_TITLE')) || 'PVM Passkey';
var msg = ObjC.unwrap(env.objectForKey('PVM_PK_MSG')) || 'Approve passkey request';

var ctx = $.LAContext.alloc.init;
var err = Ref();
// LAPolicyDeviceOwnerAuthentication = 2 (Touch ID, Apple Watch, or macOS password)
if (ctx.canEvaluatePolicyError(2, err)) {
    var done = false;
    var ok = false;
    ctx.evaluatePolicyLocalizedReasonReply(2, msg, function(success, evalErr) {
        ok = !!success;
        done = true;
    });
    var rl = $.NSRunLoop.currentRunLoop;
    while (!done) {
        rl.runUntilDate($.NSDate.dateWithTimeIntervalSinceNow(0.05));
    }
    $.exit(ok ? 0 : 2);
}

var app = Application.currentApplication();
app.includeStandardAdditions = true;
try {
    var res = app.displayDialog(msg, {
        withTitle: title,
        buttons: ['Deny', 'Allow'],
        defaultButton: 'Deny',
        cancelButton: 'Deny'
    });
    $.exit(res.buttonReturned === 'Allow' ? 0 : 2);
} catch (e) {
    $.exit(2);
}
`

func hostVerifyPasskey(ctx context.Context, req fido2.VerifyRequest) (bool, error) {
	title, msg := formatPasskeyPrompt(req)
	cmd := exec.CommandContext(ctx, "/usr/bin/osascript", "-l", "JavaScript", "-e", darwinPasskeyVerifyJXA)
	cmd.Env = append(os.Environ(),
		"PVM_PK_TITLE="+title,
		"PVM_PK_MSG="+msg,
	)
	if err := cmd.Run(); err != nil {
		return false, nil
	}
	return true, nil
}
