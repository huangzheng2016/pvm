package cli

import (
	"fmt"
	"net/url"
	"os/exec"
	"runtime"
	"strings"

	"github.com/huangzheng2016/pvm/internal/daemon"
)

type desktopView struct {
	URL      string `json:"url"`
	HostPort int    `json:"host_port"`
	Public   bool   `json:"public"`
}

const desktopUsage = "[<vm>] [--legacy|--modern] [--size WxH] [--open] [--public] [--stop] [--yes]"

func CmdDesktop(args []string) int {
	fs := newFlagSet("desktop", desktopUsage)
	size := fs.String("size", "1920x1080", "desktop resolution (with --modern, the first size; the window resizes it)")
	legacy := fs.Bool("legacy", false, "the noVNC page in a browser")
	modern := fs.Bool("modern", false, "an Xpra window on the host, with the vm's app settings (the default)")
	openBrowser := fs.Bool("open", false, "open the desktop URL in a browser (noVNC only)")
	public := fs.Bool("public", false, "listen on 0.0.0.0 (expose noVNC to the network)")
	stop := fs.Bool("stop", false, "stop the desktop session")
	yes := fs.Bool("yes", false, "start a stopped vm without asking")
	name := ""
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		name, args = args[0], args[1:]
	}
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if name == "" {
		if fs.NArg() > 1 {
			fs.Usage()
			return 2
		}
		name = fs.Arg(0)
	} else if fs.NArg() != 0 {
		fs.Usage()
		return 2
	}
	if err := checkDesktopFlags(*legacy, *modern, *public, *openBrowser, *stop); err != nil {
		return fatalf("%v", err)
	}

	p, err := mustPaths()
	if err != nil {
		return fatalf("%v", err)
	}
	c, err := ensureDaemon(p)
	if err != nil {
		return fatalf("%v", err)
	}
	name, ws, rel, err := resolveVM(c, p, name)
	if err != nil {
		return fatalf("%v", err)
	}
	if *stop {
		// stops either kind of desktop
		var v map[string]any
		if err := c.Delete("/v1/vms/"+name+"/desktop", &v); err != nil {
			return fatalf("%v", err)
		}
		fmt.Printf("desktop stopped: %s\n", name)
		return 0
	}
	if err := vmUp(c, name, *yes); err != nil {
		return fatalf("%v", err)
	}
	q := url.Values{}
	q.Set("size", *size)
	if !*legacy {
		if dir, ok := guestDir(ws, rel); ok {
			q.Set("cwd", dir)
			q.Set("cwd_root", ws.GuestPath)
		}
		return desktopXpra(c, name, q)
	}
	if *public {
		q.Set("public", "1")
	}
	var v desktopView
	if err := c.Post("/v1/vms/"+name+"/desktop?"+q.Encode(), nil, &v); err != nil {
		return fatalf("%v", err)
	}
	fmt.Printf("desktop ready: %s\n", v.URL)
	if v.Public {
		fmt.Println("WARNING: noVNC is listening on 0.0.0.0; anyone who can reach this host can attempt the VNC password")
	}
	if *openBrowser {
		switch runtime.GOOS {
		case "darwin":
			exec.Command("open", v.URL).Start()
		case "windows":
			exec.Command("rundll32", "url.dll,FileProtocolHandler", v.URL).Start()
		default:
			exec.Command("xdg-open", v.URL).Start()
		}
	}
	return 0
}

// checkDesktopFlags rejects flags that do not go together: the noVNC
// page's --open and --public mean nothing for the default Xpra window.
func checkDesktopFlags(legacy, modern, public, open, stop bool) error {
	switch {
	case legacy && modern:
		return fmt.Errorf("--legacy and --modern conflict")
	case stop && (legacy || modern):
		return fmt.Errorf("--stop stops either desktop; drop --legacy or --modern")
	case !legacy && public:
		return fmt.Errorf("--public is for the noVNC page only; pass --legacy (the default Xpra desktop listens on 127.0.0.1)")
	case !legacy && open:
		return fmt.Errorf("--open is for the noVNC page only; pass --legacy (the default Xpra desktop opens its window itself)")
	}
	return nil
}

// desktopXpra starts the VM's desktop in an Xpra window on the host.
func desktopXpra(c *daemon.Client, name string, q url.Values) int {
	client, err := findXpraClient()
	if err != nil {
		return fatalf("%v", err)
	}
	if err := prepareApp(c, name); err != nil {
		return fatalf("%v", err)
	}
	var att appAttach
	if err := c.Post("/v1/vms/"+name+"/desktop/xpra?"+q.Encode(), nil, &att); err != nil {
		return fatalf("%v", err)
	}
	if att.Connected {
		fmt.Println("the desktop is open in its xpra client")
		return 0
	}
	if err := startXpraClientAt(name, client, att); err != nil {
		return fatalf("%v; the desktop runs, retry with `pvm desktop %s`", err, name)
	}
	fmt.Println("xpra client started; the desktop opens shortly")
	return 0
}
