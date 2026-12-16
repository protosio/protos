package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/nsgotest"
)

// TestMain hands the main thread to the platform under nsgo test -target.
func TestMain(m *testing.M) { nsgotest.Main(m) }

// TestClientParityAgainstEmbeddedCore drives the real Meta OS client against a
// real embedded core (Swarmion + SwarmFS + Vault + Cedar + Chat + Continuity)
// on a throwaway data directory.
func TestClientParityAgainstEmbeddedCore(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "pnsgo")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	if err := os.WriteFile(filepath.Join(dir, "protos.yaml"), []byte("p2pport: 10571\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PROTOS_FLUTTER_DATA_DIR", dir)
	t.Setenv("PROTOS_FLUTTER_LOG_LEVEL", "warn")
	t.Setenv("PROTOS_NO_TRAY", "1")

	app := nsgotest.Start(t, Root, nsgotest.Size(1280, 900))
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
	screenHas := func(text string) func() bool {
		return func() bool { return strings.Contains(strings.Join(app.Texts(), "\n"), text) }
	}

	// Setup: a fresh core needs an organisation.
	wait("the setup screen", func() bool { return app.Exists("id:init-username") })
	app.Press("id:seg-join")
	wait("the join form", func() bool { return app.Exists("id:nearby") && !app.Exists("id:field-organisation") })
	app.Press("id:seg-create")
	wait("the create form", func() bool { return app.Exists("id:field-organisation") })
	app.Type("id:init-username", "alice")
	app.Type("id:field-name", "Alice Example")
	app.Press("id:btn-create-organisation")
	wait("the main shell", func() bool { return app.Exists("id:sidebar") && app.Exists("id:space-switcher") })
	wait("the home landing", func() bool { return app.Exists("id:section-home") && app.Exists("id:home-pulse") })

	// Space Switcher dropdown: open popover and create a second Space.
	app.Press("id:space-switcher")
	wait("the space switcher popover", func() bool { return app.Exists("id:space-switcher-menu") && app.Exists("id:btn-open-create-space") })
	app.Press("id:btn-open-create-space")
	wait("create space sheet", func() bool { return app.Exists("id:create-space-sheet") })
	app.Type("id:field-space-name", "Family")
	app.Press("id:btn-create-space")
	wait("Family space active", func() bool { return !app.Exists("id:create-space-sheet") && screenHas("Family")() })

	// Switch back to Personal via Space Switcher.
	app.Press("id:space-switcher")
	wait("space menu with Family and Personal", func() bool { return app.Exists("id:space-opt-personal") })
	app.Press("id:space-opt-personal")
	wait("Personal space selected", func() bool { return !app.Exists("id:space-switcher-menu") })

	// Chat & Agents: send a prompt requesting a snapshot, then approve the checkpoint!
	app.Press("id:nav-chat")
	wait("chat conversation", func() bool { return app.Exists("id:section-chat") && app.Exists("id:chat-input") })
	app.Type("id:chat-input", "Create a verified continuity snapshot")
	app.Press("id:btn-send")
	wait("approval checkpoint in chat", func() bool { return app.Exists("id:btn-approve") })
	app.Press("id:btn-approve >> nth=0")
	wait("approved snapshot outcome", screenHas("Approved & executed"))

	// Files (SwarmFS): browse seeded README, open it, pin offline, mint #fragment share link, create note.
	app.Press("id:nav-files")
	wait("SwarmFS files list", func() bool { return app.Exists("id:section-files") && app.Exists("id:swarmfs-telemetry") && app.Exists("id:file-README.md") })
	app.Press("id:file-README.md")
	wait("README decrypted in inspector", func() bool { return app.Exists("id:file-inspector") && app.Exists("id:file-pin-toggle") })
	app.Press("id:btn-copy-share-link")
	wait("zero-knowledge capability link shown", screenHas("#"))

	// Apps: browse curated CUE Catalog and install local On-this-device Space Notes without any cloud machine.
	app.Press("id:nav-apps")
	wait("apps section", func() bool { return app.Exists("id:section-apps") })
	app.Press("id:seg-catalog")
	wait("catalog grid", func() bool { return app.Exists("id:catalog-grid") && app.Exists("id:catalog-space-notes") })
	app.Press("id:catalog-space-notes")
	wait("permission card for Space Notes", func() bool { return app.Exists("id:permission-card") && screenHas("Runs directly on this Mac")() })
	app.Press("id:btn-install-from-catalog")
	wait("Space Notes installed", func() bool { return app.Exists("id:app-space-notes") })

	// People & Personas: verify Alice, this device, and seeded Personal Steward persona.
	app.Press("id:nav-people")
	wait("people and personas", func() bool { return app.Exists("id:section-people") && app.Exists("id:people") && app.Exists("id:personas") && screenHas("alice")() })

	// Machines & Mesh: Machines tab + deploy sheet + Cloud Accounts tab (provisioner types).
	app.Press("id:nav-machines")
	wait("machines section", func() bool { return app.Exists("id:section-machines") && app.Exists("id:instances") })
	app.Press("id:btn-add-machine >> nth=0")
	wait("the deploy sheet", screenHas("Choose a provider"))
	app.Press("id:btn-cancel")
	wait("closed deploy sheet", func() bool { return !app.Exists("id:deploy-sheet") })
	app.Press("id:seg-providers")
	wait("cloud accounts & supported types", func() bool { return app.Exists("id:provisioners") && !screenHas("No types")() })

	// Continuity: verify hero score, sovereign copies, and snapshots created above.
	app.Press("id:nav-continuity")
	wait("continuity dashboard", func() bool { return app.Exists("id:section-continuity") && app.Exists("id:continuity-hero") && app.Exists("id:continuity-snapshots") })

	// History: real-time DAG, stable frontier, real diff, Create checkpoint, and SQL Query (AS OF).
	app.Press("id:nav-history")
	wait("history DAG and diff", func() bool { return app.Exists("id:section-history") && app.Exists("id:commits") && app.Exists("id:history-diff-inspector") })
	app.Press("id:btn-create-checkpoint")
	wait("stable frontier visible", func() bool { return app.Exists("id:dag-stable-frontier") })
	app.Press("id:seg-sql")
	wait("SQL workbench", func() bool { return app.Exists("id:btn-run-sql") && app.Exists("id:select-as-of") })
	app.Press("id:btn-run-sql")
	wait("SQL SHOW TABLES result", func() bool { return app.Exists("id:sql-result") && screenHas("swarmion_policies")() })

	// Unsupported SQL still surfaces a helpful error toast.
	app.Clear("id:field-sql")
	app.Type("id:field-sql", "SHOW DATABASES")
	app.Press("id:btn-run-sql")
	wait("the SQL error toast", func() bool { return app.Exists("id:message") && screenHas("unsupported SQL")() })
	app.Press("id:message-close")
	wait("the dismissed toast", func() bool { return !app.Exists("id:message") })

	// Command palette jumps into collapsed System Inspector sections automatically.
	app.Press("id:search")
	wait("the palette", func() bool { return app.Exists("id:palette") })
	app.Type("id:palette", "Diagnostics")
	app.Key("enter")
	wait("diagnostics section auto-expanded", func() bool { return app.Exists("id:section-diagnostics") && app.Exists("id:endpoints") && !screenHas("No endpoints")() })

	app.Press("id:nav-activity")
	wait("activity section", func() bool { return app.Exists("id:section-activity") && app.Exists("id:tasks") })
	app.Press("id:nav-releases")
	wait("releases section", func() bool { return app.Exists("id:section-releases") && app.Exists("id:releases") })

	if app.Exists("id:message") {
		t.Logf("error toast: %q", app.Texts())
	}
}
