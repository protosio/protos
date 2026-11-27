package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"

	pbApic "github.com/protosio/protos/apic/proto"
	"github.com/protosio/protos/internal/apibridge"
)

// session links the Protos core in-process: no FFI, no cgo. The client only
// calls the core's typed API; product behaviour stays in core/.
type session struct {
	bridge *apibridge.Bridge
	api    pbApic.ProtosClientApiClient
}

// startConfig mirrors the Flutter macOS defaults, overridable with the same
// environment variables, so both clients share ~/.protos.
func startConfig() apibridge.StartConfig {
	dataDir := env("PROTOS_FLUTTER_DATA_DIR", defaultDataDir())
	return apibridge.StartConfig{
		ConfigFile:   env("PROTOS_FLUTTER_CONFIG_FILE", filepath.Join(dataDir, "protos.yaml")),
		DataDir:      dataDir,
		Capabilities: env("PROTOS_FLUTTER_CAPABILITIES", "default"),
		LogLevel:     env("PROTOS_FLUTTER_LOG_LEVEL", "info"),
	}
}

func startSession(ctx context.Context, cfg apibridge.StartConfig) (*session, error) {
	raw, err := json.Marshal(cfg)
	if err != nil {
		return nil, err
	}
	bridge, err := apibridge.Start(ctx, raw)
	if err != nil {
		return nil, err
	}
	api, err := bridge.Client()
	if err != nil {
		_ = bridge.Stop()
		return nil, err
	}
	return &session{bridge: bridge, api: api}, nil
}

func (s *session) stop() error {
	if s == nil {
		return nil
	}
	return s.bridge.Stop()
}

// apiError reduces a gRPC status error to its message, as the Flutter
// bridge shows it.
func apiError(err error) error { return apibridge.UserError(err) }

// describe is a failed call as the core explains it: title, hint, code.
func describe(err error) apibridge.Failure { return apibridge.Describe(err) }

func env(key, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return fallback
}

func defaultDataDir() string {
	home := strings.TrimSpace(os.Getenv("HOME"))
	if home == "" {
		return ".protos"
	}
	return filepath.Join(home, ".protos")
}
