//go:build linux

package hostinit

import (
	"context"
	"fmt"
	"net"
	"os"
	"strings"
	"time"

	pb "github.com/protosio/protos/internal/hostinit/proto"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
)

// Dial connects to the local protos-init 0600 Unix-socket gRPC server.
func Dial(socketPath string) (pb.HostInitClient, *grpc.ClientConn, error) {
	sock := strings.TrimSpace(socketPath)
	if sock == "" {
		sock = strings.TrimSpace(os.Getenv("PROTOS_HOSTINIT_SOCKET"))
	}
	if sock == "" {
		sock = DefaultSocketPath
	}
	conn, err := grpc.NewClient(
		"unix://"+sock,
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithContextDialer(func(dctx context.Context, addr string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(dctx, "unix", strings.TrimPrefix(addr, "unix://"))
		}),
	)
	if err != nil {
		return nil, nil, fmt.Errorf("dial hostinit %s: %w", sock, err)
	}
	return pb.NewHostInitClient(conn), conn, nil
}

// CommitBootIfManaged connects to the local protos-init Unix socket (if present)
// and commits a provisional A/B boot once protosd is healthy.
func CommitBootIfManaged(ctx context.Context, reason string) (bool, string, error) {
	sock := strings.TrimSpace(os.Getenv("PROTOS_HOSTINIT_SOCKET"))
	if sock == "" {
		sock = DefaultSocketPath
	}
	if _, err := os.Stat(sock); err != nil {
		if os.IsNotExist(err) {
			return false, "", nil
		}
		return false, "", err
	}

	cli, conn, err := Dial(sock)
	if err != nil {
		return false, "", err
	}
	defer conn.Close()

	cctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	resp, err := cli.CommitBoot(cctx, &pb.CommitBootRequest{Reason: reason})
	if err != nil {
		return false, "", fmt.Errorf("HostInit.CommitBoot: %w", err)
	}
	return resp.GetCommitted(), resp.GetBootEntryName(), nil
}

// QueryHostOSStatusIfManaged queries protos-init for live OS version, slot, and
// boot commit state when /run/protos-init.sock is present.
func QueryHostOSStatusIfManaged(ctx context.Context) (HostOSStatus, error) {
	sock := strings.TrimSpace(os.Getenv("PROTOS_HOSTINIT_SOCKET"))
	if sock == "" {
		sock = DefaultSocketPath
	}
	if _, err := os.Stat(sock); err != nil {
		if os.IsNotExist(err) {
			return HostOSStatus{Managed: false}, nil
		}
		return HostOSStatus{}, err
	}
	cli, conn, err := Dial(sock)
	if err != nil {
		return HostOSStatus{}, err
	}
	defer conn.Close()

	if ctx == nil {
		ctx = context.Background()
	}
	cctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	resp, err := cli.HostStatus(cctx, &pb.HostStatusRequest{})
	if err != nil {
		return HostOSStatus{}, fmt.Errorf("HostInit.HostStatus: %w", err)
	}
	return HostOSStatus{
		Managed:        true,
		ActiveSlot:     resp.GetActiveSlot(),
		InactiveSlot:   resp.GetInactiveSlot(),
		OSVersion:      resp.GetOsVersion(),
		VerityRootHash: resp.GetVerityRootHash(),
		BootCommitted:  resp.GetBootCommitted(),
		BootEntryName:  resp.GetBootEntryName(),
	}, nil
}

// RequestRebootIfManaged requests a clean PID-1 reboot through protos-init.
func RequestRebootIfManaged(ctx context.Context, reason string) error {
	sock := strings.TrimSpace(os.Getenv("PROTOS_HOSTINIT_SOCKET"))
	if sock == "" {
		sock = DefaultSocketPath
	}
	if _, err := os.Stat(sock); err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	cli, conn, err := Dial(sock)
	if err != nil {
		return err
	}
	defer conn.Close()

	if ctx == nil {
		ctx = context.Background()
	}
	cctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	_, err = cli.Reboot(cctx, &pb.RebootRequest{
		Mode:   "reboot",
		Reason: reason,
	})
	if err != nil {
		return fmt.Errorf("HostInit.Reboot: %w", err)
	}
	return nil
}
