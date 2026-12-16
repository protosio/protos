//go:build !linux

package runtime

import (
	"github.com/protosio/protos/internal/network"
)

func createNativeRuntimePlatform(_ *network.Manager, _ string) RuntimePlatform {
	return nil
}
