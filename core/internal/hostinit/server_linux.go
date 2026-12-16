//go:build linux

package hostinit

import (
	"context"
	"encoding/hex"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	pb "github.com/protosio/protos/internal/hostinit/proto"
	"golang.org/x/sys/unix"
	"google.golang.org/grpc"
)

const DefaultSocketPath = "/run/protos-init.sock"

// RuntimeState tracks host-level state owned by protos-init.
type RuntimeState struct {
	mu              sync.Mutex
	BootParams      BootParams
	Manifest        OSManifest
	BootEntry       BootEntry
	BootCommitted   bool
	StartedAt       time.Time
	TPM2Available   bool
	KVMAvailable    bool
	StateEncrypted  bool
	StateFilesystem string
	OnCommit        func()
	OnReboot        func(mode string, reason string)
}

// Server serves the offline Unix-socket HostInit gRPC API.
type Server struct {
	pb.UnimplementedHostInitServer
	state      *RuntimeState
	supervisor *Supervisor
	logf       func(string, ...any)
	stageMu    sync.Mutex
}

// NewServer creates a HostInit gRPC server.
func NewServer(state *RuntimeState, supervisor *Supervisor, logf func(string, ...any)) *Server {
	return &Server{
		state:      state,
		supervisor: supervisor,
		logf:       logf,
	}
}

// ListenAndServe binds a 0600 root-owned Unix socket and serves HostInit gRPC.
func (srv *Server) ListenAndServe(socketPath string) (*grpc.Server, error) {
	if socketPath == "" {
		socketPath = DefaultSocketPath
	}
	_ = os.MkdirAll(filepath.Dir(socketPath), 0755)
	_ = os.Remove(socketPath)

	lis, err := net.Listen("unix", socketPath)
	if err != nil {
		return nil, fmt.Errorf("listen %s: %w", socketPath, err)
	}
	if err := os.Chmod(socketPath, 0600); err != nil {
		_ = lis.Close()
		return nil, fmt.Errorf("chmod %s: %w", socketPath, err)
	}

	g := grpc.NewServer(grpc.MaxRecvMsgSize(16 * 1024 * 1024))
	pb.RegisterHostInitServer(g, srv)
	go func() {
		if err := g.Serve(lis); err != nil {
			srv.logf("gRPC server stopped: %v", err)
		}
	}()
	srv.logf("listening on %s", socketPath)
	return g, nil
}

func (srv *Server) HostStatus(_ context.Context, _ *pb.HostStatusRequest) (*pb.HostStatusResponse, error) {
	srv.state.mu.Lock()
	resp := &pb.HostStatusResponse{
		ActiveSlot:      srv.state.BootParams.Slot,
		InactiveSlot:    srv.state.BootParams.InactiveSlot(),
		OsVersion:       srv.state.Manifest.Version,
		VerityRootHash:  srv.state.BootParams.VerityRoot,
		BootCommitted:   srv.state.BootCommitted,
		BootTriesLeft:   srv.state.BootEntry.TriesLeft,
		BootTriesDone:   srv.state.BootEntry.TriesDone,
		BootEntryName:   srv.state.BootEntry.FileName,
		UptimeSeconds:   uint64(time.Since(srv.state.StartedAt).Seconds()),
		Tpm2Available:   srv.state.TPM2Available,
		KvmAvailable:    srv.state.KVMAvailable,
		StateEncrypted:  srv.state.StateEncrypted,
		StateFilesystem: srv.state.StateFilesystem,
	}
	srv.state.mu.Unlock()

	if srv.supervisor != nil {
		resp.Services = srv.supervisor.Snapshot()
	}
	return resp, nil
}

func (srv *Server) CommitBoot(_ context.Context, req *pb.CommitBootRequest) (*pb.CommitBootResponse, error) {
	srv.state.mu.Lock()
	alreadyCommitted := srv.state.BootCommitted
	entry := srv.state.BootEntry
	activeSlot := srv.state.BootParams.Slot
	srv.state.mu.Unlock()

	if alreadyCommitted || !entry.Provisional {
		srv.state.mu.Lock()
		srv.state.BootCommitted = true
		onCommit := srv.state.OnCommit
		srv.state.mu.Unlock()
		if onCommit != nil {
			onCommit()
		}
		return &pb.CommitBootResponse{
			Committed:     true,
			BootEntryName: entry.FileName,
			ActiveSlot:    activeSlot,
			Message:       "boot already committed",
		}, nil
	}

	var committed BootEntry
	err := WithESP(func(espDir string) error {
		var commitErr error
		committed, commitErr = CommitBootEntry(filepath.Join(espDir, "EFI", "Linux"), entry)
		return commitErr
	})
	if err != nil {
		return nil, fmt.Errorf("commit boot entry %s: %w", entry.FileName, err)
	}

	srv.state.mu.Lock()
	srv.state.BootEntry = committed
	srv.state.BootCommitted = true
	onCommit := srv.state.OnCommit
	srv.state.mu.Unlock()

	if onCommit != nil {
		onCommit()
	}
	srv.logf("committed boot entry %s on slot %s (reason=%q)", committed.FileName, activeSlot, req.GetReason())

	return &pb.CommitBootResponse{
		Committed:     true,
		BootEntryName: committed.FileName,
		ActiveSlot:    activeSlot,
		Message:       fmt.Sprintf("committed %s on slot %s", committed.FileName, activeSlot),
	}, nil
}

func (srv *Server) StageOSUpdate(stream pb.HostInit_StageOSUpdateServer) error {
	srv.stageMu.Lock()
	defer srv.stageMu.Unlock()

	first, err := stream.Recv()
	if err != nil {
		return fmt.Errorf("receive StageOSUpdate header: %w", err)
	}
	hdr := first.GetHeader()
	if hdr == nil {
		return fmt.Errorf("first StageOSUpdateChunk must contain header")
	}

	srv.state.mu.Lock()
	activeSlot := srv.state.BootParams.Slot
	inactiveSlot := srv.state.BootParams.InactiveSlot()
	srv.state.mu.Unlock()

	targetSlot := strings.ToUpper(strings.TrimSpace(hdr.GetTargetSlot()))
	if targetSlot == "" {
		targetSlot = inactiveSlot
	}
	if targetSlot == activeSlot {
		return fmt.Errorf("refusing to overwrite active slot %s", activeSlot)
	}
	targetLabel := SlotPartLabel(targetSlot)
	if targetLabel == "" {
		return fmt.Errorf("invalid target_slot %q", targetSlot)
	}

	targetPart, err := WaitForPartitionByLabel(targetLabel, 5*time.Second)
	if err != nil {
		return fmt.Errorf("locate target slot partition %s: %w", targetLabel, err)
	}
	activePart, err := WaitForPartitionByLabel(SlotPartLabel(activeSlot), 5*time.Second)
	if err != nil {
		return fmt.Errorf("locate active slot partition: %w", err)
	}

	rootHashBytes, err := hex.DecodeString(strings.ToLower(strings.TrimSpace(hdr.GetVerityRootHash())))
	if err != nil || len(rootHashBytes) != 32 {
		return fmt.Errorf("invalid verity_root_hash %q", hdr.GetVerityRootHash())
	}
	saltBytes, err := hex.DecodeString(strings.ToLower(strings.TrimSpace(hdr.GetVeritySalt())))
	if err != nil || len(saltBytes) == 0 {
		return fmt.Errorf("invalid verity_salt %q", hdr.GetVeritySalt())
	}

	dataBlockSize := hdr.GetVerityDataBlockSize()
	if dataBlockSize == 0 {
		dataBlockSize = DefaultVerityDataBlockSize
	}
	hashBlockSize := hdr.GetVerityHashBlockSize()
	if hashBlockSize == 0 {
		hashBlockSize = DefaultVerityHashBlockSize
	}
	tries := hdr.GetBootTries()
	if tries == 0 {
		tries = 3
	}

	dstFile, err := os.OpenFile(targetPart.DevPath, os.O_RDWR, 0)
	if err != nil {
		return fmt.Errorf("open target slot %s: %w", targetPart.DevPath, err)
	}
	defer dstFile.Close()

	srcFile, err := os.Open(activePart.DevPath)
	if err != nil {
		return fmt.Errorf("open active slot %s: %w", activePart.DevPath, err)
	}
	defer srcFile.Close()

	// Buffer UKI in tmpfs until inactive slot verity verification passes.
	ukiTmpPath := "/run/protos-staged.efi.tmp"
	ukiFile, err := os.OpenFile(ukiTmpPath, os.O_CREATE|os.O_TRUNC|os.O_RDWR, 0644)
	if err != nil {
		return fmt.Errorf("create temp UKI file: %w", err)
	}
	defer func() {
		_ = ukiFile.Close()
		_ = os.Remove(ukiTmpPath)
	}()

	var bytesWritten uint64
	var bytesCopiedLocal uint64
	var ukiWritten uint64
	copyBuf := make([]byte, 256*1024)

	for {
		chunk, err := stream.Recv()
		if err == io.EOF {
			break
		}
		if err != nil {
			return fmt.Errorf("recv update chunk: %w", err)
		}

		switch p := chunk.Payload.(type) {
		case *pb.StageOSUpdateChunk_SlotData:
			sd := p.SlotData
			if sd == nil || len(sd.Data) == 0 {
				continue
			}
			n, wErr := dstFile.WriteAt(sd.Data, int64(sd.Offset))
			if wErr != nil {
				return fmt.Errorf("write slot %s at offset %d: %w", targetSlot, sd.Offset, wErr)
			}
			bytesWritten += uint64(n)

		case *pb.StageOSUpdateChunk_CopyFromActive:
			cp := p.CopyFromActive
			if cp == nil || cp.Length == 0 {
				continue
			}
			remaining := cp.Length
			srcOff := int64(cp.SrcOffset)
			dstOff := int64(cp.DstOffset)
			for remaining > 0 {
				toRead := uint64(len(copyBuf))
				if remaining < toRead {
					toRead = remaining
				}
				n, rErr := srcFile.ReadAt(copyBuf[:toRead], srcOff)
				if rErr != nil && rErr != io.EOF {
					return fmt.Errorf("read active slot at %d: %w", srcOff, rErr)
				}
				if n == 0 {
					return fmt.Errorf("short read from active slot at %d", srcOff)
				}
				if _, wErr := dstFile.WriteAt(copyBuf[:n], dstOff); wErr != nil {
					return fmt.Errorf("copy to target slot at %d: %w", dstOff, wErr)
				}
				srcOff += int64(n)
				dstOff += int64(n)
				remaining -= uint64(n)
				bytesCopiedLocal += uint64(n)
			}

		case *pb.StageOSUpdateChunk_UkiData:
			if len(p.UkiData) == 0 {
				continue
			}
			n, wErr := ukiFile.Write(p.UkiData)
			if wErr != nil {
				return fmt.Errorf("write staged UKI: %w", wErr)
			}
			ukiWritten += uint64(n)
		}
	}

	if err := dstFile.Sync(); err != nil {
		return fmt.Errorf("sync target slot %s: %w", targetSlot, err)
	}
	if ukiWritten == 0 {
		return fmt.Errorf("no UKI data received in StageOSUpdate")
	}

	// Cryptographically verify the entire written inactive slot against dm-verity root hash
	// BEFORE touching PROTOS-ESP.
	srv.logf("verifying staged slot %s (%d data blocks, root=%s...)", targetSlot, hdr.GetVerityDataBlocks(), hdr.GetVerityRootHash()[:16])
	verityParams := VerityParams{
		DataBlocks:     hdr.GetVerityDataBlocks(),
		DataBlockSize:  dataBlockSize,
		HashBlockSize:  hashBlockSize,
		HashStartBlock: hdr.GetVerityDataBlocks(),
		Salt:           saltBytes,
		RootHash:       rootHashBytes,
	}
	if err := VerifyVerityImage(dstFile, verityParams); err != nil {
		return fmt.Errorf("staged slot %s failed dm-verity verification: %w", targetSlot, err)
	}

	if _, err := ukiFile.Seek(0, io.SeekStart); err != nil {
		return err
	}
	ukiBytes, err := io.ReadAll(ukiFile)
	if err != nil {
		return err
	}

	version := strings.TrimSpace(hdr.GetVersion())
	if version == "" {
		version = fmt.Sprintf("slot-%s-%d", strings.ToLower(targetSlot), time.Now().Unix())
	}
	entryName := FormatProvisionalEntry("protos-"+version, tries)

	if err := WithESP(func(espDir string) error {
		linuxDir := filepath.Join(espDir, "EFI", "Linux")
		if err := os.MkdirAll(linuxDir, 0755); err != nil {
			return err
		}
		tmpESP := filepath.Join(linuxDir, "."+entryName+".tmp")
		finalESP := filepath.Join(linuxDir, entryName)
		if err := os.WriteFile(tmpESP, ukiBytes, 0644); err != nil {
			return fmt.Errorf("write %s: %w", tmpESP, err)
		}
		if f, err := os.Open(tmpESP); err == nil {
			_ = f.Sync()
			_ = f.Close()
		}
		if err := os.Rename(tmpESP, finalESP); err != nil {
			_ = os.Remove(tmpESP)
			return fmt.Errorf("rename %s -> %s: %w", tmpESP, finalESP, err)
		}
		if dirFD, err := os.Open(linuxDir); err == nil {
			_ = dirFD.Sync()
			_ = dirFD.Close()
		}
		return nil
	}); err != nil {
		return fmt.Errorf("install staged UKI to ESP: %w", err)
	}

	srv.logf("staged OS %s into slot %s (written=%d copied_local=%d uki=%s)",
		version, targetSlot, bytesWritten, bytesCopiedLocal, entryName)

	return stream.SendAndClose(&pb.StageOSUpdateResponse{
		TargetSlot:       targetSlot,
		StagedEntryName:  entryName,
		VerityRootHash:   hdr.GetVerityRootHash(),
		BytesWritten:     bytesWritten,
		BytesCopiedLocal: bytesCopiedLocal,
		Message:          fmt.Sprintf("staged %s on slot %s as %s", version, targetSlot, entryName),
	})
}

func (srv *Server) Reboot(_ context.Context, req *pb.RebootRequest) (*pb.RebootResponse, error) {
	mode := strings.ToLower(strings.TrimSpace(req.GetMode()))
	if mode == "" {
		mode = "reboot"
	}
	if mode != "reboot" && mode != "poweroff" {
		return nil, fmt.Errorf("unsupported reboot mode %q (expected reboot or poweroff)", mode)
	}
	srv.state.mu.Lock()
	onReboot := srv.state.OnReboot
	srv.state.mu.Unlock()
	if onReboot != nil {
		go func() {
			time.Sleep(150 * time.Millisecond)
			onReboot(mode, req.GetReason())
		}()
	}
	return &pb.RebootResponse{
		Accepted: true,
		Message:  fmt.Sprintf("scheduled %s", mode),
	}, nil
}

func (srv *Server) RestartService(_ context.Context, req *pb.RestartServiceRequest) (*pb.RestartServiceResponse, error) {
	if srv.supervisor == nil {
		return nil, fmt.Errorf("supervisor not initialized")
	}
	if err := srv.supervisor.Restart(req.GetName()); err != nil {
		return nil, err
	}
	return &pb.RestartServiceResponse{
		Restarted: true,
		Message:   fmt.Sprintf("restarting %s", req.GetName()),
	}, nil
}

func (srv *Server) StreamDiagnostics(req *pb.DiagnosticsRequest, stream pb.HostInit_StreamDiagnosticsServer) error {
	source := strings.ToLower(strings.TrimSpace(req.GetSource()))
	if source == "" {
		source = "protosd"
	}
	maxBytes := req.GetMaxBytes()
	if maxBytes == 0 {
		maxBytes = 256 * 1024
	}

	var path string
	switch source {
	case "dmesg", "kmsg":
		return streamKmsg(stream, maxBytes)
	case "protosd":
		path = "/state/logs/protosd.log"
	case "protos-init", "init":
		path = "/state/logs/protos-init.log"
	default:
		return fmt.Errorf("unknown diagnostics source %q", source)
	}

	data, err := readTailFile(path, maxBytes)
	if err != nil {
		return err
	}
	return stream.Send(&pb.DiagnosticsChunk{
		Source: source,
		Data:   data,
	})
}

func streamKmsg(stream pb.HostInit_StreamDiagnosticsServer, maxBytes uint64) error {
	fd, err := unix.Open("/dev/kmsg", unix.O_RDONLY|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		return fmt.Errorf("open /dev/kmsg: %w", err)
	}
	defer unix.Close(fd)

	buf := make([]byte, 8192)
	var total uint64
	for total < maxBytes {
		n, err := unix.Read(fd, buf)
		if err != nil {
			if err == unix.EAGAIN || err == unix.EWOULDBLOCK {
				break
			}
			if err == unix.EPIPE {
				continue // ring buffer wrapped
			}
			return err
		}
		if n <= 0 {
			break
		}
		if err := stream.Send(&pb.DiagnosticsChunk{
			Source: "dmesg",
			Data:   append([]byte(nil), buf[:n]...),
		}); err != nil {
			return err
		}
		total += uint64(n)
	}
	return nil
}

func readTailFile(path string, maxBytes uint64) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return nil, err
	}
	size := uint64(st.Size())
	if size > maxBytes {
		if _, err := f.Seek(int64(size-maxBytes), io.SeekStart); err != nil {
			return nil, err
		}
	}
	return io.ReadAll(io.LimitReader(f, int64(maxBytes)))
}
