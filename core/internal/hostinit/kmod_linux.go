//go:build linux

package hostinit

import (
	"bufio"
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/unix"
)

// ModuleLoader loads uncompressed .ko Linux kernel modules via finit_module(2)
// in dependency order using modules.dep.
type ModuleLoader struct {
	modDir string
	deps   map[string][]string // relPath -> []depRelPath
	byName map[string]string   // normalized module name -> relPath
	loaded map[string]bool
}

// NewModuleLoader parses modules.dep under /lib/modules/<uname -r> (or baseDir/<uname -r>).
func NewModuleLoader(baseDir string) (*ModuleLoader, error) {
	var uts unix.Utsname
	if err := unix.Uname(&uts); err != nil {
		return nil, fmt.Errorf("uname: %w", err)
	}
	release := string(bytes.TrimRight(uts.Release[:], "\x00"))
	if baseDir == "" {
		baseDir = "/lib/modules"
	}
	modDir := filepath.Join(baseDir, release)
	depPath := filepath.Join(modDir, "modules.dep")

	ml := &ModuleLoader{
		modDir: modDir,
		deps:   map[string][]string{},
		byName: map[string]string{},
		loaded: map[string]bool{},
	}

	// Pre-populate already loaded modules from /proc/modules.
	if raw, err := os.ReadFile("/proc/modules"); err == nil {
		sc := bufio.NewScanner(bytes.NewReader(raw))
		for sc.Scan() {
			fields := strings.Fields(sc.Text())
			if len(fields) > 0 {
				ml.loaded[normalizeModName(fields[0])] = true
			}
		}
	}

	f, err := os.Open(depPath)
	if err != nil {
		return ml, err
	}
	defer f.Close()

	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		target, depStr, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		target = strings.TrimSpace(target)
		depList := strings.Fields(depStr)
		ml.deps[target] = depList
		ml.byName[modNameFromPath(target)] = target
	}
	if err := sc.Err(); err != nil {
		return ml, err
	}
	return ml, nil
}

// Load loads a module and all its dependencies. Missing modules return nil so
// built-in (=y) or arch-specific modules do not break boot.
func (ml *ModuleLoader) Load(name string) error {
	norm := normalizeModName(name)
	if ml.loaded[norm] {
		return nil
	}
	relPath, ok := ml.byName[norm]
	if !ok {
		return nil
	}
	return ml.loadRel(relPath, map[string]bool{})
}

func (ml *ModuleLoader) loadRel(relPath string, visiting map[string]bool) error {
	norm := modNameFromPath(relPath)
	if ml.loaded[norm] || visiting[relPath] {
		return nil
	}
	visiting[relPath] = true

	// Dependencies in modules.dep are listed in reverse order (immediate deps first).
	deps := ml.deps[relPath]
	for i := len(deps) - 1; i >= 0; i-- {
		if err := ml.loadRel(deps[i], visiting); err != nil {
			return err
		}
	}

	fullPath := filepath.Join(ml.modDir, relPath)
	fd, err := unix.Open(fullPath, unix.O_RDONLY|unix.O_CLOEXEC, 0)
	if err != nil {
		return fmt.Errorf("open module %s: %w", fullPath, err)
	}
	defer unix.Close(fd)

	if err := unix.FinitModule(fd, "", 0); err != nil && err != unix.EEXIST {
		return fmt.Errorf("finit_module(%s): %w", relPath, err)
	}
	ml.loaded[norm] = true
	return nil
}

func normalizeModName(name string) string {
	name = strings.TrimSpace(name)
	name = strings.TrimSuffix(name, ".ko.zst")
	name = strings.TrimSuffix(name, ".ko.xz")
	name = strings.TrimSuffix(name, ".ko.gz")
	name = strings.TrimSuffix(name, ".ko")
	return strings.ReplaceAll(name, "-", "_")
}

func modNameFromPath(relPath string) string {
	return normalizeModName(filepath.Base(relPath))
}
