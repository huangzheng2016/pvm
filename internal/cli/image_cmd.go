package cli

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/huangzheng2016/pvm/internal/image"
	"github.com/huangzheng2016/pvm/internal/paths"
)

type cliImageRecord struct {
	Spec          string   `json:"spec"`
	Distro        string   `json:"distro"`
	ImageVersion  string   `json:"image_version"`
	Kind          string   `json:"kind"` // golden | base
	Version       int      `json:"version,omitempty"`
	File          string   `json:"file"`
	SizeBytes     int64    `json:"size_bytes"`
	BuiltAt       string   `json:"built_at,omitempty"`
	QEMUBuild     string   `json:"qemu_build,omitempty"`
	RecipeVersion int      `json:"recipe_version,omitempty"`
	Outdated      bool     `json:"outdated,omitempty"`
	Latest        bool     `json:"latest,omitempty"`
	Default       bool     `json:"default,omitempty"`
	UsedBy        []string `json:"used_by"`
}

func parseBaseSpecFromFilename(name string) (distro, ver, spec string) {
	stem := strings.TrimSuffix(name, ".qcow2")
	parts := strings.Split(stem, "-")
	if len(parts) >= 3 {
		distro = parts[0]
		ver = strings.Join(parts[1:len(parts)-1], "-")
		spec = distro + ":" + ver
		return distro, ver, spec
	}
	return "", "", stem
}

func buildCLIImageRecords(p *paths.Paths) ([]cliImageRecord, []image.LocalImage, []image.GoldenEntry, error) {
	imgs, err := image.List(p.Images)
	if err != nil {
		return nil, nil, nil, err
	}
	goldens, err := image.ListGolden(p.Images)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("golden catalog: %w", err)
	}
	users, err := image.FindImageUsers(p.VMs)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("scan vm backing files: %w", err)
	}
	defImg := loadDefaults(p).DefaultImage

	latestVer := map[string]int{}
	for _, g := range goldens {
		key := g.Distro + ":" + g.ImageVersion
		if g.Version > latestVer[key] {
			latestVer[key] = g.Version
		}
	}

	records := make([]cliImageRecord, 0, len(goldens)+len(imgs))
	for _, g := range goldens {
		spec := g.Distro + ":" + g.ImageVersion
		full := filepath.Join(image.GoldenDir(p.Images), g.File)
		var size int64
		if fi, err := os.Stat(full); err == nil {
			size = fi.Size()
		}
		usedBy := image.ImageUsersForPath(users, full)
		if usedBy == nil {
			usedBy = []string{}
		}
		builtAt := ""
		if !g.BuiltAt.IsZero() {
			builtAt = g.BuiltAt.UTC().Format(time.RFC3339)
		}
		records = append(records, cliImageRecord{
			Spec:          spec,
			Distro:        g.Distro,
			ImageVersion:  g.ImageVersion,
			Kind:          "golden",
			Version:       g.Version,
			File:          g.File,
			SizeBytes:     size,
			BuiltAt:       builtAt,
			QEMUBuild:     g.QEMUBuild,
			RecipeVersion: g.RecipeVersion,
			Outdated:      g.Outdated(),
			Latest:        g.Version == latestVer[spec],
			Default:       defImg != "" && spec == defImg,
			UsedBy:        usedBy,
		})
	}
	for _, im := range imgs {
		distro, ver, spec := parseBaseSpecFromFilename(im.Name)
		usedBy := image.ImageUsersForPath(users, im.Path)
		if usedBy == nil {
			usedBy = []string{}
		}
		records = append(records, cliImageRecord{
			Spec:         spec,
			Distro:       distro,
			ImageVersion: ver,
			Kind:         "base",
			File:         im.Name,
			SizeBytes:    im.Size,
			Default:      defImg != "" && spec == defImg,
			UsedBy:       usedBy,
		})
	}
	return records, imgs, goldens, nil
}

func formatBytesHuman(n int64) string {
	switch {
	case n >= 1<<30:
		return fmt.Sprintf("%.1f GB", float64(n)/(1<<30))
	case n >= 1<<20:
		return fmt.Sprintf("%d MB", n>>20)
	case n >= 1<<10:
		return fmt.Sprintf("%d KB", n>>10)
	default:
		return fmt.Sprintf("%d B", n)
	}
}

func cmdImageList(p *paths.Paths, args []string) int {
	rest := scanJSONFlag(args)
	if len(rest) != 0 {
		return fatalf("usage: pvm image list [--json]")
	}
	records, imgs, goldens, err := buildCLIImageRecords(p)
	if err != nil {
		return fatalf("%v", err)
	}
	if jsonOutput {
		if imgs == nil {
			imgs = []image.LocalImage{}
		}
		if goldens == nil {
			goldens = []image.GoldenEntry{}
		}
		return failErr(writeJSONOut(map[string]any{
			"status": "completed",
			"data": map[string]any{
				"base":    imgs,
				"golden":  goldens,
				"records": records,
			},
		}))
	}
	if len(records) == 0 {
		fmt.Println("no images; run `pvm image fetch ubuntu:26.04`")
		return 0
	}
	tw := tabwriter.NewWriter(os.Stdout, 0, 2, 2, ' ', 0)
	fmt.Fprintln(tw, "SPEC\tKIND\tVER\tSIZE\tBUILT\tQEMU\tSTATE\tUSED BY")
	for _, r := range records {
		ver := "-"
		if r.Kind == "golden" {
			ver = fmt.Sprintf("v%d", r.Version)
		}
		built := "-"
		if r.BuiltAt != "" {
			if t, err := time.Parse(time.RFC3339, r.BuiltAt); err == nil {
				built = t.Local().Format("2006-01-02 15:04")
			}
		}
		q := r.QEMUBuild
		if q == "" {
			q = "-"
		}
		var flags []string
		if r.Latest {
			flags = append(flags, "latest")
		}
		if r.Default {
			flags = append(flags, "default")
		}
		if r.Outdated {
			flags = append(flags, "outdated")
		}
		state := "-"
		if len(flags) > 0 {
			state = strings.Join(flags, ",")
		}
		used := "-"
		if len(r.UsedBy) > 0 {
			used = strings.Join(r.UsedBy, ",")
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n",
			r.Spec, r.Kind, ver, formatBytesHuman(r.SizeBytes), built, q, state, used)
	}
	tw.Flush()
	return 0
}

func parseImageVersionArg(s string) (int, error) {
	s = strings.TrimPrefix(strings.ToLower(strings.TrimSpace(s)), "v")
	n, err := strconv.Atoi(s)
	if err != nil || n <= 0 {
		return 0, fmt.Errorf("invalid golden version %q (expected e.g. v1)", s)
	}
	return n, nil
}

// confirmImageRemoval asks on a terminal; without one the caller must pass -y.
func confirmImageRemoval(prompt string) bool {
	return stdinIsTTY() && confirmAction(os.Stdin, os.Stderr, prompt)
}

func cmdImageRm(p *paths.Paths, args []string) int {
	args = scanJSONFlag(args)
	fs := newFlagSet("image rm", "<distro:version> [vN] [--base] [-y|--yes] [--json]")
	base := fs.Bool("base", false, "remove the cached base image instead of golden image(s)")
	yes := fs.Bool("y", false, "skip confirmation prompt")
	yesLong := fs.Bool("yes", false, "skip confirmation prompt")

	var pos, flagArgs []string
	for _, a := range args {
		if strings.HasPrefix(a, "-") {
			flagArgs = append(flagArgs, a)
		} else {
			pos = append(pos, a)
		}
	}
	if err := fs.Parse(flagArgs); err != nil {
		return 2
	}
	pos = append(pos, fs.Args()...)
	if len(pos) < 1 || len(pos) > 2 {
		fs.Usage()
		return 2
	}
	spec := pos[0]
	ref, err := image.Resolve(spec)
	if err != nil {
		return failErr(err)
	}
	ver := 0
	if len(pos) == 2 {
		if *base {
			return fatalf("cannot pass both a golden version %q and --base", pos[1])
		}
		ver, err = parseImageVersionArg(pos[1])
		if err != nil {
			return fatalf("%v", err)
		}
	}
	users, err := image.FindImageUsers(p.VMs)
	if err != nil {
		return fatalf("scan vm backing files: %v", err)
	}
	confirmed := *yes || *yesLong || jsonOutput

	if *base {
		full := filepath.Join(p.Images, ref.FileName())
		if used := image.ImageUsersForPath(users, full); len(used) > 0 {
			return fatalf("cannot remove base image %s: used by VM(s): %s", spec, strings.Join(used, ", "))
		}
		if _, err := os.Stat(full); err != nil {
			return fatalf("base image %s not found", spec)
		}
		if !confirmed && !confirmImageRemoval(fmt.Sprintf("remove cached base image %s (%s)?", spec, ref.FileName())) {
			return fatalf("aborted; pass -y to skip confirmation")
		}
		name, reclaimed, err := image.RemoveBaseImage(p.Images, spec)
		if err != nil {
			return fatalf("remove base image %s: %v", spec, err)
		}
		if jsonOutput {
			return failErr(writeJSONOut(map[string]any{
				"status": "completed",
				"data":   map[string]any{"removed": []string{name}, "reclaimed_bytes": reclaimed},
			}))
		}
		fmt.Printf("removed base image %s (%s reclaimed)\n", name, formatBytesHuman(reclaimed))
		return 0
	}

	goldens, err := image.ListGolden(p.Images)
	if err != nil {
		return fatalf("golden catalog: %v", err)
	}
	var targets []image.GoldenEntry
	for _, g := range goldens {
		if g.Distro == ref.Distro && g.ImageVersion == ref.Version && (ver == 0 || g.Version == ver) {
			targets = append(targets, g)
		}
	}
	if len(targets) == 0 {
		if ver > 0 {
			return fatalf("golden image %s v%d not found", spec, ver)
		}
		return fatalf("no golden images found for %s", spec)
	}
	for _, g := range targets {
		full := filepath.Join(image.GoldenDir(p.Images), g.File)
		if used := image.ImageUsersForPath(users, full); len(used) > 0 {
			return fatalf("cannot remove golden image %s v%d: used by VM(s): %s", spec, g.Version, strings.Join(used, ", "))
		}
	}
	if !confirmed {
		label := fmt.Sprintf("all %d golden version(s) of %s", len(targets), spec)
		if ver > 0 {
			label = fmt.Sprintf("golden image %s v%d", spec, ver)
		}
		if !confirmImageRemoval("remove " + label + "?") {
			return fatalf("aborted; pass -y to skip confirmation")
		}
	}
	removed, reclaimed, err := image.RemoveGolden(p.Images, ref.Distro, ref.Version, ver)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return fatalf("golden image %s not found", spec)
		}
		return fatalf("remove golden image: %v", err)
	}
	names := make([]string, 0, len(removed))
	for _, r := range removed {
		names = append(names, r.File)
	}
	if jsonOutput {
		return failErr(writeJSONOut(map[string]any{
			"status": "completed",
			"data":   map[string]any{"removed": names, "reclaimed_bytes": reclaimed},
		}))
	}
	fmt.Printf("removed %d golden image(s) (%s reclaimed): %s\n", len(names), formatBytesHuman(reclaimed), strings.Join(names, ", "))
	return 0
}

func cmdImagePrune(p *paths.Paths, args []string) int {
	args = scanJSONFlag(args)
	fs := newFlagSet("image prune", "[-y|--yes] [--dry-run] [--json]")
	yes := fs.Bool("y", false, "skip confirmation prompt")
	yesLong := fs.Bool("yes", false, "skip confirmation prompt")
	dryRun := fs.Bool("dry-run", false, "show what would be removed without deleting files")
	if err := fs.Parse(args); err != nil || fs.NArg() != 0 {
		fs.Usage()
		return 2
	}
	goldens, err := image.ListGolden(p.Images)
	if err != nil {
		return fatalf("golden catalog: %v", err)
	}
	users, err := image.FindImageUsers(p.VMs)
	if err != nil {
		return fatalf("scan vm backing files: %v", err)
	}
	latestVer := map[string]int{}
	for _, g := range goldens {
		key := g.Distro + ":" + g.ImageVersion
		if g.Version > latestVer[key] {
			latestVer[key] = g.Version
		}
	}
	var oldGoldens []image.GoldenEntry
	var oldBytes int64
	for _, g := range goldens {
		key := g.Distro + ":" + g.ImageVersion
		if g.Version == latestVer[key] {
			continue
		}
		full := filepath.Join(image.GoldenDir(p.Images), g.File)
		if len(image.ImageUsersForPath(users, full)) > 0 {
			continue
		}
		if fi, err := os.Stat(full); err == nil {
			oldBytes += fi.Size()
		}
		oldGoldens = append(oldGoldens, g)
	}
	orphans, orphanBytes, err := image.PruneOrphans(p.Images, users, true)
	if err != nil {
		return fatalf("scan orphan images: %v", err)
	}
	totalFiles := len(oldGoldens) + len(orphans)
	totalBytes := oldBytes + orphanBytes
	if totalFiles == 0 {
		if jsonOutput {
			return failErr(writeJSONOut(map[string]any{
				"status": "completed",
				"data":   map[string]any{"dry_run": *dryRun, "removed": []string{}, "reclaimed_bytes": int64(0)},
			}))
		}
		fmt.Println("nothing to prune")
		return 0
	}

	var names []string
	for _, g := range oldGoldens {
		names = append(names, g.File)
	}
	names = append(names, orphans...)

	if *dryRun {
		if jsonOutput {
			return failErr(writeJSONOut(map[string]any{
				"status": "completed",
				"data":   map[string]any{"dry_run": true, "removed": names, "reclaimed_bytes": totalBytes},
			}))
		}
		fmt.Printf("would prune %d file(s) (%s):\n", len(names), formatBytesHuman(totalBytes))
		for _, n := range names {
			fmt.Printf("  %s\n", n)
		}
		return 0
	}

	confirmed := *yes || *yesLong || jsonOutput
	if !confirmed && !confirmImageRemoval(fmt.Sprintf("prune %d unreferenced image file(s) (%s)?", len(names), formatBytesHuman(totalBytes))) {
		return fatalf("aborted; pass -y to skip confirmation")
	}

	var reclaimed int64
	var removedNames []string
	for _, g := range oldGoldens {
		rem, sz, err := image.RemoveGolden(p.Images, g.Distro, g.ImageVersion, g.Version)
		if err != nil {
			return fatalf("prune %s: %v", g.File, err)
		}
		reclaimed += sz
		for _, r := range rem {
			removedNames = append(removedNames, r.File)
		}
	}
	remOrphans, oBytes, err := image.PruneOrphans(p.Images, users, false)
	if err != nil {
		return fatalf("prune orphan files: %v", err)
	}
	reclaimed += oBytes
	removedNames = append(removedNames, remOrphans...)

	if jsonOutput {
		return failErr(writeJSONOut(map[string]any{
			"status": "completed",
			"data":   map[string]any{"dry_run": false, "removed": removedNames, "reclaimed_bytes": reclaimed},
		}))
	}
	fmt.Printf("pruned %d file(s) (%s reclaimed)\n", len(removedNames), formatBytesHuman(reclaimed))
	return 0
}
