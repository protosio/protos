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
	app.Type("id:init-username", "alice")
	app.Type("id:field-name", "Alice Example")
	app.Press("id:btn-create")
	wait("the main shell", func() bool { return app.Exists("id:sidebar") })

	// Overview: the user and this device.
	wait("the user overview", screenHas("alice"))
	wait("the organisation", screenHas("home"))
	wait("this device", func() bool { return !screenHas("No devices")() })

	sections := []struct {
		section Section
		probe   string
	}{
		{SectionApps, "id:apps"},
		{SectionProvisioners, "id:provisioners"},
		{SectionInstances, "id:instances"},
		{SectionTasks, "id:tasks"},
		{SectionReleases, "id:releases"},
		{SectionDvc, "id:runtime-peers"},
		{SectionStatus, "id:endpoints"},
		{SectionOverview, "id:devices"},
	}
	for _, s := range sections {
		app.Press("id:nav-" + string(s.section))
		wait(string(s.section)+" section", func() bool { return app.Exists("id:section-"+string(s.section)) && app.Exists(s.probe) })
	}

	// Supported provisioner types come from the core.
	app.Press("id:nav-provisioners")
	wait("provisioner types", func() bool { return !screenHas("No types")() })

	// Status: the embedded core reports itself and its endpoints.
	app.Press("id:nav-status")
	wait("core endpoints", func() bool { return !screenHas("No endpoints")() })

	// DVC: the head commit and the SQL shell.
	app.Press("id:nav-dvc")
	wait("the head commit", func() bool { return !screenHas("No commits")() })
	app.Press("id:btn-open-sql-shell")
	wait("the SQL shell", func() bool { return app.Exists("id:btn-run-sql") })
	app.Press("id:btn-run-sql")
	wait("the SQL result", func() bool { return app.Exists("id:sql-result") && screenHas("organisations")() })
	// A refused statement reports its error in the message bar.
	app.Clear("id:field-sql")
	app.Type("id:field-sql", "SHOW DATABASES")
	app.Press("id:btn-run-sql")
	wait("the SQL error", func() bool {
		return app.Exists("id:message") && strings.Contains(app.Find("id:message").Text, "unsupported SQL")
	})
	app.Press("id:btn-dismiss")
	wait("the dismissed message", func() bool { return !app.Exists("id:message") })

	// Instances: the deploy flow opens and lists the core's provisioners.
	app.Press("id:nav-instances")
	app.Press("id:btn-new-vm")
	wait("the deploy flow", screenHas("Choose Provisioner"))
	app.Press("id:btn-←-instances")
	wait("the instances list", func() bool { return app.Exists("id:instances") })

	// An action error from a regular section reaches the message bar.
	app.Press("id:nav-apps")
	wait("the apps section", func() bool { return app.Exists("id:apps") })
	app.Type("id:field-name", "web")
	app.Type("id:field-installer", "docker.io/library/nginx:latest")
	app.Type("id:field-instance", "no-such-instance")
	app.Press("id:btn-create")
	wait("the create error", func() bool { return app.Exists("id:message") && app.Find("id:message").Text != "" })
	t.Logf("create app error: %q", app.Find("id:message").Text)
	app.Press("id:btn-dismiss")

	// Network appears only when the core supports it.
	if app.Exists("id:nav-network") {
		app.Press("id:nav-network")
		wait("the network section", func() bool { return app.Exists("id:section-network") })
	} else {
		t.Log("network is not supported by this core; the Network section is hidden as in Flutter")
	}

	if app.Exists("id:message") {
		t.Logf("message bar: %q", app.Find("id:message").Text)
	}
}
