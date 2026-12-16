package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

// TestScreens captures every Meta OS section in light and dark on a real macOS
// window (`task -t clients/macos-nsgo/Taskfile.yml screenshots`).
func TestScreens(t *testing.T) {
	for _, appearance := range []struct {
		name string
		dark bool
	}{{"light", false}, {"dark", true}} {
		t.Run(appearance.name, func(t *testing.T) {
			dir, err := os.MkdirTemp("/tmp", "pnsgo")
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = os.RemoveAll(dir) })
			if err := os.WriteFile(filepath.Join(dir, "protos.yaml"), []byte("p2pport: 10572\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			t.Setenv("PROTOS_FLUTTER_DATA_DIR", dir)
			t.Setenv("PROTOS_FLUTTER_LOG_LEVEL", "warn")
			t.Setenv("PROTOS_NO_TRAY", "1")

			app := nsgotest.Start(t, Root, nsgotest.Size(1280, 820), nsgotest.Environment(core.Environment{Dark: appearance.dark}))
			wait := func(what string, cond func() bool) {
				t.Helper()
				deadline := time.Now().Add(90 * time.Second)
				for !cond() {
					if time.Now().After(deadline) {
						t.Fatalf("timed out waiting for %s; screen: %q", what, app.Texts())
					}
					time.Sleep(50 * time.Millisecond)
					app.Settle()
				}
			}
			shot := func(name string) {
				time.Sleep(350 * time.Millisecond)
				app.Settle()
				app.Screenshot(appearance.name + "-" + name)
			}

			wait("the setup screen", func() bool { return app.Exists("id:init-username") })
			shot("setup")
			app.Type("id:init-username", "alice")
			app.Type("id:field-name", "Alice Example")
			app.Press("id:btn-create-organisation")
			wait("the main shell", func() bool { return app.Exists("id:section-home") && app.Exists("id:home-pulse") })
			shot("home")

			// Space Switcher dropdown
			app.Press("id:space-switcher")
			wait("space switcher menu", func() bool { return app.Exists("id:space-switcher-menu") })
			shot("space-switcher")
			app.Key("escape")

			for _, section := range []Section{
				SectionChat, SectionApps, SectionFiles, SectionPeople,
				SectionMachines, SectionContinuity, SectionHistory,
			} {
				app.Press("id:nav-" + string(section))
				wait(string(section), func() bool { return app.Exists("id:section-" + string(section)) })
				shot(string(section))
			}

			// History SQL Query tab
			app.Press("id:nav-history")
			wait("history section", func() bool { return app.Exists("id:seg-sql") })
			app.Press("id:seg-sql")
			wait("SQL workbench", func() bool { return app.Exists("id:btn-run-sql") })
			app.Press("id:btn-run-sql")
			wait("SQL result", func() bool { return app.Exists("id:sql-result") })
			shot("history-sql")

			// Catalog view
			app.Press("id:nav-apps")
			wait("apps section", func() bool { return app.Exists("id:seg-catalog") })
			app.Press("id:seg-catalog")
			wait("catalog grid", func() bool { return app.Exists("id:catalog-grid") })
			shot("apps-catalog")

			// Palette
			app.Press("id:search")
			wait("the palette", func() bool { return app.Exists("id:palette") })
			shot("palette")
			app.Key("escape")

			// Error toast
			app.Press("id:nav-history")
			app.Press("id:seg-sql")
			wait("SQL field", func() bool { return app.Exists("id:field-sql") })
			app.Clear("id:field-sql")
			app.Type("id:field-sql", "SHOW DATABASES")
			app.Press("id:btn-run-sql")
			wait("the error toast", func() bool {
				return app.Exists("id:message") && strings.Contains(strings.Join(app.Texts(), "\n"), "unsupported SQL")
			})
			shot("error-toast")
		})
	}
}
