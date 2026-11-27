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

// TestScreens captures every section in light and dark on a real macOS
// window (`task screenshots`). Headless runs skip it: they have no pixels.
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
				time.Sleep(400 * time.Millisecond) // let transitions finish
				app.Settle()
				app.Screenshot(appearance.name + "-" + name)
			}

			wait("the setup screen", func() bool { return app.Exists("id:init-username") })
			shot("setup")
			app.Type("id:init-username", "alice")
			app.Type("id:field-name", "Alice Example")
			app.Press("id:btn-create-organisation")
			wait("the main shell", func() bool { return app.Exists("id:section-home") })
			shot("apps-created-toast")

			for _, section := range allSections {
				if !app.Exists("id:nav-" + string(section)) {
					continue
				}
				app.Press("id:nav-" + string(section))
				wait(string(section), func() bool { return app.Exists("id:section-" + string(section)) })
				shot(string(section))
			}

			// The sheets, the palette and an invite.
			app.Press("id:nav-apps")
			wait("the apps section", func() bool { return app.Exists("id:btn-install-app") })
			app.Press("id:btn-install-app >> nth=0")
			wait("the install sheet", func() bool { return app.Exists("id:install-sheet") })
			app.Type("id:field-name", "nextcloud")
			app.Type("id:field-installer", "nextcloud/server:29")
			shot("apps-install-sheet")
			app.Press("id:btn-cancel")
			wait("closed install", func() bool { return !app.Exists("id:install-sheet") })

			app.Press("id:nav-machines")
			wait("the machines section", func() bool { return app.Exists("id:btn-add-machine") })
			app.Press("id:btn-add-machine >> nth=0")
			wait("the deploy sheet", func() bool { return app.Exists("id:deploy-sheet") })
			shot("machines-deploy-sheet")
			app.Press("id:btn-cancel")
			wait("closed deploy", func() bool { return !app.Exists("id:deploy-sheet") })

			app.Press("id:nav-people")
			wait("the people section", func() bool { return app.Exists("id:btn-invite-user") })
			app.Press("id:btn-invite-user")
			wait("the invite", func() bool { return app.Exists("id:invite-new_user") || app.Exists("id:message") })
			shot("people-invite")

			app.Press("id:search")
			wait("the palette", func() bool { return app.Exists("id:palette") })
			shot("palette")
			app.Key("escape")

			// An error toast, as a failed action reports it.
			app.Press("id:nav-sync")
			wait("the sync section", func() bool { return app.Exists("id:seg-sql") })
			app.Press("id:seg-sql")
			wait("the SQL shell", func() bool { return app.Exists("id:field-sql") })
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
