//go:build linux

// protos-m2-oci-app is the minimal static Go workload packaged as an OCI image
// to verify Milestone 2 live under gVisor (runsc --network=sandbox) + Option-A WireGuard IPv6.
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"
)

type whoamiResp struct {
	AppID             string   `json:"app_id"`
	IPv6              string   `json:"ipv6"`
	PID               int      `json:"pid"`
	Runtime           string   `json:"runtime"`
	KernelVersion     string   `json:"kernel_version"`
	Interfaces        []string `json:"interfaces"`
	HasWG0            bool     `json:"has_wg0"`
	DataPersisted     bool     `json:"data_persisted"`
	HostEscapeBlocked bool     `json:"host_escape_blocked"`
}

type probeResp struct {
	OK     bool   `json:"ok"`
	Status int    `json:"status,omitempty"`
	Body   string `json:"body,omitempty"`
	Error  string `json:"error,omitempty"`
}

func main() {
	appID := strings.TrimSpace(os.Getenv("APPID"))
	if appID == "" {
		appID = "unknown"
	}
	ipv6 := strings.TrimSpace(os.Getenv("PROTOS_APP_IPV6"))
	port := strings.TrimSpace(os.Getenv("LISTEN_PORT"))
	if port == "" {
		port = "8080"
	}

	// Verify /data persistent Btrfs volume is writable.
	dataPersisted := false
	if st, err := os.Stat("/data"); err == nil && st.IsDir() {
		marker := "/data/marker-" + appID + ".txt"
		if err := os.WriteFile(marker, []byte("persisted:"+appID+"\n"), 0644); err == nil {
			if raw, err := os.ReadFile(marker); err == nil && strings.Contains(string(raw), "persisted:"+appID) {
				dataPersisted = true
			}
		}
	}

	// Verify host sensitive paths are NOT visible inside the sandbox.
	hostEscapeBlocked := true
	for _, sensitive := range []string{"/run/protos-init.sock", "/run/protos/netns", "/state/runtime", "/os/manifest.json"} {
		if _, err := os.Stat(sensitive); err == nil {
			hostEscapeBlocked = false
		}
	}

	kernelVer := "unknown"
	if raw, err := os.ReadFile("/proc/version"); err == nil {
		kernelVer = strings.TrimSpace(string(raw))
	}

	ifaces, hasWG0 := listInterfaces()
	fmt.Printf("[m2-oci-app] starting app_id=%s ipv6=%s pid=%d data_persisted=%v host_escape_blocked=%v has_wg0=%v ifaces=%v kernel=%q\n",
		appID, ipv6, os.Getpid(), dataPersisted, hostEscapeBlocked, hasWG0, ifaces, kernelVer)

	mux := http.NewServeMux()
	mux.HandleFunc("/whoami", func(w http.ResponseWriter, r *http.Request) {
		curIfaces, curHasWG0 := listInterfaces()
		resp := whoamiResp{
			AppID:             appID,
			IPv6:              ipv6,
			PID:               os.Getpid(),
			Runtime:           "oci-gvisor",
			KernelVersion:     kernelVer,
			Interfaces:        curIfaces,
			HasWG0:            curHasWG0,
			DataPersisted:     dataPersisted,
			HostEscapeBlocked: hostEscapeBlocked,
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(resp)
	})

	httpClient := &http.Client{
		Timeout: 2500 * time.Millisecond,
		Transport: &http.Transport{
			DialContext: (&net.Dialer{Timeout: 1800 * time.Millisecond}).DialContext,
		},
	}

	mux.HandleFunc("/probe", func(w http.ResponseWriter, r *http.Request) {
		target := strings.TrimSpace(r.URL.Query().Get("url"))
		w.Header().Set("Content-Type", "application/json")
		if target == "" {
			_ = json.NewEncoder(w).Encode(probeResp{OK: false, Error: "missing url"})
			return
		}
		req, err := http.NewRequestWithContext(r.Context(), http.MethodGet, target, nil)
		if err != nil {
			_ = json.NewEncoder(w).Encode(probeResp{OK: false, Error: err.Error()})
			return
		}
		resp, err := httpClient.Do(req)
		if err != nil {
			_ = json.NewEncoder(w).Encode(probeResp{OK: false, Error: err.Error()})
			return
		}
		defer resp.Body.Close()
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		_ = json.NewEncoder(w).Encode(probeResp{
			OK:     resp.StatusCode >= 200 && resp.StatusCode < 300,
			Status: resp.StatusCode,
			Body:   strings.TrimSpace(string(body)),
		})
	})

	listenAddr := "[::]:" + port
	if ipv6 != "" {
		listenAddr = net.JoinHostPort(ipv6, port)
	}
	ln, err := net.Listen("tcp6", listenAddr)
	if err != nil {
		fmt.Fprintf(os.Stderr, "[m2-oci-app] listen tcp6 %s failed: %v\n", listenAddr, err)
		os.Exit(1)
	}
	fmt.Printf("[m2-oci-app] listening on %s\n", listenAddr)

	srv := &http.Server{Handler: mux}
	go func() {
		sigCh := make(chan os.Signal, 2)
		signal.Notify(sigCh, syscall.SIGTERM, syscall.SIGINT)
		<-sigCh
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = srv.Shutdown(ctx)
	}()

	if err := srv.Serve(ln); err != nil && err != http.ErrServerClosed {
		fmt.Fprintf(os.Stderr, "[m2-oci-app] serve error: %v\n", err)
		os.Exit(1)
	}
}

func listInterfaces() ([]string, bool) {
	ifaces, err := net.Interfaces()
	if err != nil {
		return nil, false
	}
	out := make([]string, 0, len(ifaces))
	hasWG0 := false
	for _, iface := range ifaces {
		if strings.HasPrefix(iface.Name, "wg") {
			hasWG0 = true
		}
		addrs, _ := iface.Addrs()
		parts := make([]string, 0, len(addrs))
		for _, a := range addrs {
			parts = append(parts, a.String())
		}
		out = append(out, fmt.Sprintf("%s[%s]", iface.Name, strings.Join(parts, ",")))
	}
	return out, hasWG0
}
