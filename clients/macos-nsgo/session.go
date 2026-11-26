package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"time"

	pbApic "github.com/protosio/protos/apic/proto"
	"github.com/protosio/protos/internal/apibridge"
)

// session links the Protos core in-process: no FFI, no cgo. It only
// forwards user intent to the core's typed API and hands back what the
// core returns; product behaviour stays in core/.
type session struct {
	bridge *apibridge.Bridge
	api    pbApic.ProtosClientApiClient
}

// startConfig mirrors the Flutter macOS defaults, overridable with the
// same environment variables, so both clients share ~/.protos.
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

// userInfo is a comparable snapshot of GetUserInfoResponse for signals.
type userInfo struct {
	Username, Name, OrganisationID, OrganisationName string
	IsAdmin                                          bool
}

func (s *session) userInfo(ctx context.Context) (userInfo, error) {
	resp, err := s.api.GetUserInfo(ctx, &pbApic.GetUserInfoRequest{})
	if err != nil {
		return userInfo{}, apibridge.UserError(err)
	}
	return userInfo{
		Username:         resp.GetUsername(),
		Name:             resp.GetName(),
		OrganisationID:   resp.GetOrganisationId(),
		OrganisationName: resp.GetOrganisationName(),
		IsAdmin:          resp.GetIsAdmin(),
	}, nil
}

func (s *session) initUser(ctx context.Context, username, name, organisation string) error {
	_, err := s.api.Init(ctx, &pbApic.InitRequest{Username: username, Name: name, Organisation: organisation})
	return apibridge.UserError(err)
}

type instanceRow struct {
	Name, Status, PublicIP, InternalIP, Cloud, Location, Version, Admin string
}

func (s *session) instances(ctx context.Context) ([]instanceRow, error) {
	resp, err := s.api.GetInstances(ctx, &pbApic.GetInstancesRequest{})
	if err != nil {
		return nil, apibridge.UserError(err)
	}
	rows := make([]instanceRow, 0, len(resp.GetInstances()))
	for _, in := range resp.GetInstances() {
		rows = append(rows, instanceRow{
			Name:       in.GetName(),
			Status:     in.GetStatus(),
			PublicIP:   in.GetPublicIp(),
			InternalIP: in.GetInternalIp(),
			Cloud:      in.GetCloudName(),
			Location:   in.GetLocation(),
			Version:    in.GetProtosVersion(),
			Admin:      in.GetAdminApiReachability(),
		})
	}
	return rows, nil
}

// watchChanges calls onChange for every change the core reports until
// ctx ends, reconnecting after a stream error.
func (s *session) watchChanges(ctx context.Context, onChange func(), onError func(error)) {
	for ctx.Err() == nil {
		stream, err := s.api.WatchChanges(ctx, &pbApic.WatchChangesRequest{HeartbeatIntervalMs: 15000})
		if err == nil {
			for {
				ev, recvErr := stream.Recv()
				if recvErr != nil {
					err = recvErr
					break
				}
				if len(ev.GetTableNames()) > 0 || ev.GetRuntimeChanged() {
					onChange()
				}
			}
		}
		if ctx.Err() != nil {
			return
		}
		onError(apibridge.UserError(err))
		select {
		case <-ctx.Done():
			return
		case <-time.After(2 * time.Second):
		}
	}
}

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
