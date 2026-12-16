//go:build linux

package hostinit

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"sync"
	"syscall"
	"time"
	"unsafe"

	pb "github.com/protosio/protos/internal/hostinit/proto"
	"golang.org/x/sys/unix"
)

// ServiceSpec defines a child daemon supervised by protos-init.
type ServiceSpec struct {
	Name    string
	Binary  string
	Args    []string
	Env     []string
	WorkDir string
	LogPath string
}

type managedService struct {
	spec         ServiceSpec
	mu           sync.Mutex
	cmd          *exec.Cmd
	pid          int32
	status       string
	restarts     uint32
	lastExitCode int32
	lastError    string
	restartCh    chan struct{}
	stopCh       chan struct{}
	stoppedCh    chan struct{}
}

// Supervisor runs supervised services and reaps orphaned zombie processes for PID 1.
type Supervisor struct {
	mu       sync.RWMutex
	services map[string]*managedService
	logf     func(string, ...any)
	console  io.Writer
	stopOnce sync.Once
}

// NewSupervisor creates a PID 1 process supervisor and starts background zombie reaping.
func NewSupervisor(logf func(string, ...any), console io.Writer) *Supervisor {
	s := &Supervisor{
		services: map[string]*managedService{},
		logf:     logf,
		console:  console,
	}
	go s.reapOrphans()
	return s
}

// StartService begins supervising spec in a background goroutine.
func (s *Supervisor) StartService(spec ServiceSpec) {
	ms := &managedService{
		spec:      spec,
		status:    "starting",
		restartCh: make(chan struct{}, 1),
		stopCh:    make(chan struct{}),
		stoppedCh: make(chan struct{}),
	}
	s.mu.Lock()
	s.services[spec.Name] = ms
	s.mu.Unlock()
	go s.runLoop(ms)
}

// Restart triggers a clean restart of the named service.
func (s *Supervisor) Restart(name string) error {
	s.mu.RLock()
	ms, ok := s.services[name]
	s.mu.RUnlock()
	if !ok {
		return fmt.Errorf("unknown service %q", name)
	}
	ms.mu.Lock()
	if ms.cmd != nil && ms.cmd.Process != nil {
		_ = ms.cmd.Process.Signal(syscall.SIGTERM)
	}
	ms.mu.Unlock()
	select {
	case ms.restartCh <- struct{}{}:
	default:
	}
	return nil
}

// StopAll sends SIGTERM (then SIGKILL after grace period) to all supervised services.
func (s *Supervisor) StopAll(grace time.Duration) {
	s.stopOnce.Do(func() {
		s.mu.RLock()
		list := make([]*managedService, 0, len(s.services))
		for _, ms := range s.services {
			list = append(list, ms)
		}
		s.mu.RUnlock()

		for _, ms := range list {
			close(ms.stopCh)
			ms.mu.Lock()
			if ms.cmd != nil && ms.cmd.Process != nil {
				_ = ms.cmd.Process.Signal(syscall.SIGTERM)
			}
			ms.mu.Unlock()
		}

		deadline := time.Now().Add(grace)
		for _, ms := range list {
			rem := time.Until(deadline)
			if rem < 0 {
				rem = 0
			}
			select {
			case <-ms.stoppedCh:
			case <-time.After(rem):
				ms.mu.Lock()
				if ms.cmd != nil && ms.cmd.Process != nil {
					_ = ms.cmd.Process.Signal(syscall.SIGKILL)
				}
				ms.mu.Unlock()
			}
		}
	})
}

// Snapshot returns current protobuf ServiceState entries.
func (s *Supervisor) Snapshot() []*pb.ServiceState {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]*pb.ServiceState, 0, len(s.services))
	for _, ms := range s.services {
		ms.mu.Lock()
		out = append(out, &pb.ServiceState{
			Name:         ms.spec.Name,
			Pid:          ms.pid,
			Status:       ms.status,
			Restarts:     ms.restarts,
			LastExitCode: ms.lastExitCode,
			LastError:    ms.lastError,
		})
		ms.mu.Unlock()
	}
	return out
}

func (s *Supervisor) runLoop(ms *managedService) {
	defer close(ms.stoppedCh)
	backoff := 500 * time.Millisecond

	for {
		select {
		case <-ms.stopCh:
			ms.mu.Lock()
			ms.status = "stopped"
			ms.pid = 0
			ms.mu.Unlock()
			return
		default:
		}

		logWriter, closeLog := s.openServiceLog(ms.spec.LogPath)
		cmd := exec.Command(ms.spec.Binary, ms.spec.Args...)
		cmd.Dir = ms.spec.WorkDir
		cmd.Env = ms.spec.Env
		cmd.Stdout = logWriter
		cmd.Stderr = logWriter
		cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}

		startedAt := time.Now()
		err := cmd.Start()
		if err != nil {
			closeLog()
			ms.mu.Lock()
			ms.status = "failed"
			ms.pid = 0
			ms.lastExitCode = -1
			ms.lastError = err.Error()
			ms.restarts++
			ms.mu.Unlock()
			s.logf("service %s failed to start: %v", ms.spec.Name, err)
		} else {
			ms.mu.Lock()
			ms.cmd = cmd
			ms.pid = int32(cmd.Process.Pid)
			ms.status = "running"
			ms.lastError = ""
			ms.mu.Unlock()
			s.logf("started service %s (pid=%d)", ms.spec.Name, cmd.Process.Pid)

			waitErr := cmd.Wait()
			closeLog()

			exitCode := int32(0)
			errMsg := ""
			if waitErr != nil {
				errMsg = waitErr.Error()
				if exitErr, ok := waitErr.(*exec.ExitError); ok {
					exitCode = int32(exitErr.ExitCode())
				} else {
					exitCode = -1
				}
			}

			ms.mu.Lock()
			ms.cmd = nil
			ms.pid = 0
			ms.lastExitCode = exitCode
			ms.lastError = errMsg
			ms.status = "exited"
			ms.restarts++
			ms.mu.Unlock()
			s.logf("service %s exited (code=%d err=%q)", ms.spec.Name, exitCode, errMsg)

			// Reset backoff if service stayed up for at least 15s.
			if time.Since(startedAt) >= 15*time.Second {
				backoff = 500 * time.Millisecond
			}
		}

		select {
		case <-ms.stopCh:
			ms.mu.Lock()
			ms.status = "stopped"
			ms.mu.Unlock()
			return
		case <-ms.restartCh:
			backoff = 500 * time.Millisecond
		case <-time.After(backoff):
			if backoff < 5*time.Second {
				backoff *= 2
			}
		}
	}
}

type safeMultiWriter struct {
	writers []io.Writer
}

func (w safeMultiWriter) Write(p []byte) (int, error) {
	for _, dst := range w.writers {
		if dst != nil {
			_, _ = dst.Write(p)
		}
	}
	return len(p), nil
}

func (s *Supervisor) openServiceLog(logPath string) (io.Writer, func()) {
	if logPath == "" {
		if s.console != nil {
			return safeMultiWriter{writers: []io.Writer{s.console}}, func() {}
		}
		return io.Discard, func() {}
	}
	_ = os.MkdirAll(filepath.Dir(logPath), 0755)
	f, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0644)
	if err != nil {
		if s.console != nil {
			return safeMultiWriter{writers: []io.Writer{s.console}}, func() {}
		}
		return io.Discard, func() {}
	}
	if s.console != nil {
		return safeMultiWriter{writers: []io.Writer{f, s.console}}, func() { _ = f.Close() }
	}
	return safeMultiWriter{writers: []io.Writer{f}}, func() { _ = f.Close() }
}

// reapOrphans reaps any orphaned grandchild processes reparented to PID 1.
// It explicitly skips direct supervised child PIDs so exec.Cmd.Wait can collect them cleanly.
func (s *Supervisor) reapOrphans() {
	sigCh := make(chan os.Signal, 32)
	signal.Notify(sigCh, syscall.SIGCHLD)
	defer signal.Stop(sigCh)

	for range sigCh {
		for {
			// Check if we can safely reap non-managed children via waitid/WNOWAIT first
			// so we never steal exit statuses from exec.Cmd.Wait().
			var siginfo unix.Siginfo
			err := unix.Waitid(unix.P_ALL, 0, &siginfo, unix.WEXITED|unix.WNOHANG|unix.WNOWAIT, nil)
			if err != nil || siginfo.Signo == 0 {
				break
			}
			// On Linux 64-bit (amd64/arm64), siginfo_t._sifields._sigchld.si_pid is at byte offset 16.
			pid := *(*int32)(unsafe.Add(unsafe.Pointer(&siginfo), 16))
			if pid <= 0 {
				break
			}
			if s.isManagedPID(pid) {
				// Let exec.Cmd.Wait() collect it.
				break
			}
			var ws unix.WaitStatus
			reaped, err := unix.Wait4(int(pid), &ws, unix.WNOHANG, nil)
			if err != nil || reaped <= 0 {
				break
			}
		}
	}
}

func (s *Supervisor) isManagedPID(pid int32) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, ms := range s.services {
		ms.mu.Lock()
		match := ms.pid == pid
		ms.mu.Unlock()
		if match {
			return true
		}
	}
	return false
}
