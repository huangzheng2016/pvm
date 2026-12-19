package desktop

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"

	"github.com/huangzheng2016/pvm/internal/exit"
	"github.com/huangzheng2016/pvm/internal/qemu"
)

// QEMUState is what the QEMU page and the Settings panel show. It is read
// without the daemon, so it also works on the WSL page, and never changes
// anything.
type QEMUState struct {
	// Ready is false until a default build is set: the app then shows its
	// QEMU page.
	Ready        bool   `json:"ready"`
	Default      string `json:"default"`
	DefaultLabel string `json:"default_label"`
	// Problem is why VMs cannot start now, as the daemon reports it.
	Problem string `json:"problem"`
	// Blocked names the clusters the daemon could not recover for want of
	// a usable QEMU.
	Blocked     []string        `json:"blocked"`
	Recommended QEMURecommended `json:"recommended"`
	Official    QEMUOfficial    `json:"official"`
}

type QEMURecommended struct {
	ID        string `json:"id"` // empty when this pvm pins none for the host
	SizeMB    int64  `json:"size_mb"`
	Installed bool   `json:"installed"`
}

type QEMUOfficial struct {
	Found   bool   `json:"found"`
	Label   string `json:"label"`
	Version string `json:"version"`
	Path    string `json:"path"`
	// Problem says how to install it when it is not found.
	Problem    string `json:"problem"`
	Registered bool   `json:"registered"`
}

// QEMUBuild is one registered build, for the Settings panel.
type QEMUBuild struct {
	ID        string `json:"id"`
	Label     string `json:"label"`
	Source    string `json:"source"` // project or official
	Version   string `json:"version"`
	Path      string `json:"path"`
	Default   bool   `json:"default"`
	Virtio9p  bool   `json:"virtio_9p"`
	Withdrawn string `json:"withdrawn"`
	// PerfVM: this pvm validated the build for PerfVM under WHPX.
	PerfVM bool `json:"perfvm"`
	// Virgl: this pvm validated the build's virgl GPU and the probe found
	// the device, so a VM on it can have one.
	Virgl bool `json:"virgl"`
	// SizeMB and InstalledAt (RFC 3339) are known for project builds only:
	// pvm keeps their files.
	SizeMB      int64  `json:"size_mb"`
	InstalledAt string `json:"installed_at"`
}

// QEMUPinned is a project build this pvm pins for the host, which
// `pvm qemu install <tag>` can download.
type QEMUPinned struct {
	ID          string `json:"id"`
	SizeMB      int64  `json:"size_mb"`
	Recommended bool   `json:"recommended"`
	Installed   bool   `json:"installed"`
	Withdrawn   string `json:"withdrawn"`
}

// QEMULeftover is a folder `pvm qemu gc` removes.
type QEMULeftover struct {
	Path   string `json:"path"`
	Reason string `json:"reason"`
	SizeMB int64  `json:"size_mb"`
}

// qemuEnv makes the CLI set up native QEMU on Windows even where the auto
// backend would pick WSL: the QEMU page is how a user moves the app to
// native. macOS and Linux have the native backend only.
var (
	qemuEnv        []string
	qemuEnvDisplay string
)

func init() {
	if runtime.GOOS == "windows" {
		qemuEnv = []string{"PVM_BACKEND=native"}
		qemuEnvDisplay = "PVM_BACKEND=native "
	}
}

func (a *App) readQEMU(status *daemonStatus) QEMUState {
	var q QEMUState
	q.Ready = qemu.Ready(a.p)
	st, err := qemu.LoadState(a.p)
	if err != nil {
		q.Problem = err.Error()
		st = &qemu.State{}
	}
	if b := st.Find(st.Default); b != nil {
		q.Default, q.DefaultLabel = b.ID, b.Label()
	}
	if pins, err := qemu.LoadPins(); err == nil {
		if tag := pins.RecommendedTag(); tag != "" {
			h, _ := pins.Host(tag)
			q.Recommended = QEMURecommended{ID: tag, SizeMB: (h.Size + 1<<20 - 1) >> 20, Installed: st.Find(tag) != nil}
		}
	}
	q.Official = a.official()
	q.Official.Registered = st.Find(qemu.OfficialID) != nil
	if status != nil {
		if len(status.QEMUProblems) > 0 && q.Problem == "" {
			q.Problem = status.QEMUProblems[0]
		}
		for _, b := range status.BlockedClusters {
			q.Blocked = append(q.Blocked, fmt.Sprintf("cluster %d: %s", b.Cluster, b.Reason))
		}
	}
	if q.Blocked == nil {
		q.Blocked = []string{}
	}
	return q
}

// official is detected once and again after CheckQEMUAgain: it probes the
// platform's official QEMU channel (Homebrew, distro packages or MSYS2).
func (a *App) official() QEMUOfficial {
	a.officialMu.Lock()
	defer a.officialMu.Unlock()
	if a.officialCache == nil {
		var o QEMUOfficial
		if found, err := a.detectOfficial(); err != nil {
			o.Problem = err.Error()
		} else {
			o = QEMUOfficial{Found: true, Label: qemu.ChannelLabel(found.Channel), Version: found.PackageVersion, Path: found.System}
		}
		a.officialCache = &o
	}
	return *a.officialCache
}

// CheckQEMUAgain forgets the official QEMU detection, after the user
// installed QEMU through the platform's package manager.
func (a *App) CheckQEMUAgain() error {
	a.officialMu.Lock()
	a.officialCache = nil
	a.officialMu.Unlock()
	return nil
}

// QEMUBuilds lists the registered builds.
func (a *App) QEMUBuilds() ([]QEMUBuild, error) {
	st, err := qemu.LoadState(a.p)
	if err != nil {
		return nil, err
	}
	pins, err := qemu.LoadPins()
	if err != nil {
		return nil, err
	}
	out := []QEMUBuild{}
	for _, b := range st.Builds {
		qb := QEMUBuild{ID: b.ID, Label: b.Label(), Source: b.Source, Version: b.Version, Path: b.System, Default: b.ID == st.Default, Virtio9p: b.Caps.Virtio9p, PerfVM: pins.DeclaresFor(b.BuildIdentity)[qemu.DeclareWHPXAVX],
			Virgl: pins.DeclaresFor(b.BuildIdentity)[qemu.DeclareVirgl] && b.Caps.Virgl}
		if b.Source == qemu.SourceProject {
			qb.Withdrawn = pins.RevokedReason(b.ID)
		}
		if b.Dir != "" {
			// builds/<tag>, which holds the files of every arch
			dir := filepath.Dir(b.Dir)
			qb.SizeMB = qemu.DirSize(dir) >> 20
			if fi, err := os.Stat(dir); err == nil {
				qb.InstalledAt = fi.ModTime().UTC().Format(time.RFC3339)
			}
		}
		out = append(out, qb)
	}
	return out, nil
}

// QEMUPinned lists the builds this pvm pins for the host, newest first.
func (a *App) QEMUPinned() ([]QEMUPinned, error) {
	st, err := qemu.LoadState(a.p)
	if err != nil {
		return nil, err
	}
	pins, err := qemu.LoadPins()
	if err != nil {
		return nil, err
	}
	out := []QEMUPinned{}
	for tag := range pins.Builds {
		h, ok := pins.Host(tag)
		if !ok {
			continue
		}
		out = append(out, QEMUPinned{ID: tag, SizeMB: (h.Size + 1<<20 - 1) >> 20, Recommended: tag == pins.RecommendedTag(),
			Installed: st.Find(tag) != nil, Withdrawn: pins.RevokedReason(tag)})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID > out[j].ID })
	return out, nil
}

// QEMULeftovers lists what `pvm qemu gc` would remove.
func (a *App) QEMULeftovers() ([]QEMULeftover, error) {
	out := []QEMULeftover{}
	for _, l := range qemu.Leftovers(a.p) {
		out = append(out, QEMULeftover{Path: l.Path, Reason: l.Reason, SizeMB: l.Size >> 20})
	}
	return out, nil
}

// qemuTask runs a pvm qemu command and lets the backend be resolved
// again afterwards: with a default set, auto picks native.
func (a *App) qemuTask(title string, argv ...string) Task {
	jsonStream := len(argv) >= 2 && argv[0] == "qemu" && argv[1] == "install"
	t := a.runTask(title, []step{{argv: argv, display: qemuEnvDisplay + commandLine(argv...), env: qemuEnv, json: jsonStream, cancellable: jsonStream}})
	a.backendMu.Lock()
	a.backendName = ""
	a.backendMu.Unlock()
	return t
}

// InstallQEMU installs the build this pvm recommends and makes it the
// default.
func (a *App) InstallQEMU() (Task, error) {
	return a.qemuTask("Install QEMU", "qemu", "install", "--use", "-y"), nil
}

// InstallQEMUBuild downloads a pinned build without making it the
// default.
func (a *App) InstallQEMUBuild(tag string) (Task, error) {
	if !qemu.ValidTag(tag) {
		return Task{}, fmt.Errorf("%q is not a QEMU build", tag)
	}
	return a.qemuTask("Install QEMU "+tag, "qemu", "install", tag, "-y"), nil
}

// InstallQEMUVia installs a pinned QEMU build (or the recommended build when
// tag is empty) routing the download through via (an exit, exit group,
// split-rule group, "direct", or empty for default).
func (a *App) InstallQEMUVia(tag, via string) (Task, error) {
	tag = strings.TrimSpace(tag)
	via = strings.TrimSpace(via)
	if tag != "" && !qemu.ValidTag(tag) {
		return Task{}, fmt.Errorf("%q is not a QEMU build", tag)
	}
	if via != "" && !exit.ValidName(via) {
		return Task{}, fmt.Errorf("invalid exit name %q", via)
	}
	argv := []string{"qemu", "install"}
	title := "Install QEMU"
	if tag != "" {
		argv = append(argv, tag)
		title = "Install QEMU " + tag
	} else {
		argv = append(argv, "--use")
	}
	if via != "" {
		argv = append(argv, "--via", via)
	}
	argv = append(argv, "-y")
	return a.qemuTask(title, argv...), nil
}

// CleanQEMU runs `pvm qemu gc`, which deletes the folders QEMULeftovers
// lists; the page lists them before it asks.
func (a *App) CleanQEMU(confirmed bool) (Task, error) {
	if !confirmed {
		return Task{}, errors.New("removing the QEMU leftovers was not confirmed")
	}
	return a.qemuTask("Remove QEMU leftovers", "qemu", "gc", "-y"), nil
}

// InstallQEMUFromFile installs a downloaded pvm-qemu archive; pvm accepts
// it only when its SHA-256 is one it pins.
func (a *App) InstallQEMUFromFile(path string) (Task, error) {
	if !filepath.IsAbs(path) || !strings.HasSuffix(strings.ToLower(path), ".tar.gz") {
		return Task{}, fmt.Errorf("%q is not a pvm-qemu .tar.gz archive", path)
	}
	if fi, err := os.Stat(path); err != nil || !fi.Mode().IsRegular() {
		return Task{}, fmt.Errorf("%s cannot be read", path)
	}
	return a.qemuTask("Install QEMU from a file", "qemu", "install", "--file", path, "--use", "-y"), nil
}

// UseOfficialQEMU checks the official QEMU and makes it the default.
func (a *App) UseOfficialQEMU() (Task, error) {
	a.CheckQEMUAgain()
	return a.qemuTask("Use the official QEMU", "qemu", "use", qemu.OfficialID), nil
}

func checkQEMUID(id string) error {
	if id != qemu.OfficialID && !qemu.ValidTag(id) {
		return fmt.Errorf("%q is not a QEMU build", id)
	}
	return nil
}

func (a *App) UseQEMU(id string) (Task, error) {
	if err := checkQEMUID(id); err != nil {
		return Task{}, err
	}
	return a.qemuTask("Use QEMU "+id, "qemu", "use", id), nil
}

// RemoveQEMU needs confirmed: a project build's files are deleted.
func (a *App) RemoveQEMU(id string, confirmed bool) (Task, error) {
	if err := checkQEMUID(id); err != nil {
		return Task{}, err
	}
	if !confirmed {
		return Task{}, fmt.Errorf("removing QEMU build %s was not confirmed", id)
	}
	return a.qemuTask("Remove QEMU "+id, "qemu", "rm", id, "-y"), nil
}

// PickQEMUArchive shows a file dialog for a pvm-qemu archive; it returns
// "" when cancelled.
func (a *App) PickQEMUArchive() (string, error) {
	if a.pickFile == nil {
		return "", errors.New("no file dialog here")
	}
	return a.pickFile("Choose a pvm-qemu archive", "*.tar.gz")
}
