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

// TestClientParityAgainstEmbeddedCore drives the real client against a real
// embedded core on a throwaway data directory: it creates an organisation
// through the setup screen, then opens every section and checks that its
// data and controls render.
func TestClientParityAgainstEmbeddedCore(t *testing.T) {
	// A short path: macOS caps Unix socket paths (the core's API socket) at
	// 104 bytes, and t.TempDir() paths are longer.
	dir, err := os.MkdirTemp("/tmp", "pnsgo")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	// Its own P2P port, so the test runs beside a running Protos client.
	if err := os.WriteFile(filepath.Join(dir, "protos.yaml"), []byte("p2pport: 10571\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PROTOS_FLUTTER_DATA_DIR", dir)
	t.Setenv("PROTOS_FLUTTER_LOG_LEVEL", "warn")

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
	// The Create/Join switch changes the form.
	app.Press("id:seg-join")
	wait("the join form", func() bool { return app.Exists("id:nearby") && !app.Exists("id:field-organisation") })
	app.Press("id:seg-create")
	wait("the create form", func() bool { return app.Exists("id:field-organisation") })
	app.Type("id:init-username", "alice")
	app.Type("id:field-name", "Alice Example")
	app.Press("id:btn-create-organisation")
	wait("the main shell", func() bool { return app.Exists("id:sidebar") })
	// The window opens on Home, which walks a new organisation through its first steps.
	wait("the home landing", func() bool { return app.Exists("id:section-home") && app.Exists("id:getting-started") })

	// People: the user and this device.
	app.Press("id:nav-people")
	wait("the user overview", screenHas("alice"))
	wait("the organisation", screenHas("home"))
	wait("this device", func() bool { return !screenHas("No devices")() })

	sections := []struct {
		section Section
		probe   string
	}{
		{SectionHome, "id:launcher"},
		{SectionApps, "id:apps"},
		{SectionMachines, "id:instances"},
		{SectionActivity, "id:tasks"},
		{SectionSync, "id:runtime-peers"},
		{SectionProviders, "id:provisioners"},
		{SectionReleases, "id:releases"},
		{SectionDiagnostics, "id:endpoints"},
		{SectionPeople, "id:people"},
	}
	for _, s := range sections {
		app.Press("id:nav-" + string(s.section))
		wait(string(s.section)+" section", func() bool { return app.Exists("id:section-"+string(s.section)) && app.Exists(s.probe) })
	}

	// Supported provisioner types come from the core.
	app.Press("id:nav-providers")
	wait("provisioner types", func() bool { return !screenHas("No types")() })

	// Status: the embedded core reports itself and its endpoints.
	app.Press("id:nav-diagnostics")
	wait("core endpoints", func() bool { return !screenHas("No endpoints")() })

	// Sync: the head commit and the SQL shell.
	app.Press("id:nav-sync")
	wait("the head commit", func() bool { return !screenHas("No commits")() })
	app.Press("id:seg-sql")
	wait("the SQL console", func() bool { return app.Exists("id:btn-run-sql") })
	app.Press("id:btn-run-sql")
	wait("the SQL result", func() bool { return app.Exists("id:sql-result") && screenHas("organisations")() })
	// A refused statement reports its error in the error toast.
	app.Clear("id:field-sql")
	app.Type("id:field-sql", "SHOW DATABASES")
	app.Press("id:btn-run-sql")
	wait("the SQL error toast", func() bool { return app.Exists("id:message") && screenHas("unsupported SQL")() })
	app.Press("id:message-close")
	wait("the dismissed toast", func() bool { return !app.Exists("id:message") })

	// Machines: the add-machine sheet opens on the provider step.
	app.Press("id:nav-machines")
	app.Press("id:btn-add-machine >> nth=0")
	wait("the deploy sheet", screenHas("Choose a provider"))
	app.Press("id:btn-cancel")
	wait("the machines section", func() bool { return !app.Exists("id:deploy-sheet") && app.Exists("id:instances") })

	// Apps: the install sheet needs a machine before it can install.
	app.Press("id:nav-apps")
	wait("the apps section", func() bool { return app.Exists("id:apps") })
	app.Press("id:btn-install-app >> nth=0")
	wait("the install sheet", func() bool { return app.Exists("id:install-sheet") })
	app.Type("id:field-name", "web")
	app.Type("id:field-installer", "docker.io/library/nginx:latest")
	if app.Enabled("id:btn-install") {
		t.Fatal("Install is enabled without a machine")
	}
	app.Press("id:btn-cancel")
	wait("the closed install sheet", func() bool { return !app.Exists("id:install-sheet") })

	// The command palette opens from the search field and jumps to a place.
	app.Press("id:search")
	wait("the palette", func() bool { return app.Exists("id:palette") })
	app.Type("id:palette", "Activity")
	app.Key("enter")
	wait("the activity section", func() bool { return app.Exists("id:section-activity") })

	// Network appears only when the core supports it.
	if app.Exists("id:nav-network") {
		app.Press("id:nav-network")
		wait("the network section", func() bool { return app.Exists("id:section-network") })
	} else {
		t.Log("network is not supported by this core; the Network section is hidden as in Flutter")
	}

	if app.Exists("id:message") {
		t.Logf("error toast: %q", app.Texts())
	}
}
