//go:build unix

package scanner

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/processing"
	"github.com/Velvet-Project/velvet-server/internal/storage"
)

// The subprocess owns no descendants or services. A parent watchdog kills its
// process group, including when a regression blocks inside the initial open.
func TestScannerConfinedOpen(t *testing.T) {
	if root := os.Getenv("VELVET_SCANNER_OPEN_ROOT"); root != "" {
		testScannerConfinedOpenChild(t, root, os.Getenv("VELVET_SCANNER_OPEN_CASE"))
		return
	}
	for _, scenario := range []string{"regular", "replacement", "fifo"} {
		t.Run(scenario, func(t *testing.T) {
			root := t.TempDir()
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestScannerConfinedOpen$", "-test.v")
			cmd.Env = []string{"VELVET_SCANNER_OPEN_ROOT=" + root, "VELVET_SCANNER_OPEN_CASE=" + scenario,
				"TMPDIR=" + root, "GOMAXPROCS=2"}
			cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
			cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
			cmd.WaitDelay = time.Second
			output, err := cmd.CombinedOutput()
			if err != nil {
				t.Fatalf("child failed (watchdog=%v): %v\n%s", ctx.Err(), err, output)
			}
		})
	}
}

func testScannerConfinedOpenChild(t *testing.T, root, scenario string) {
	// Constant limits: Rlimit is uint64 on Linux and darwin, int64 on FreeBSD.
	for resource, limit := range map[int]syscall.Rlimit{syscall.RLIMIT_CPU: {Cur: 3, Max: 3},
		syscall.RLIMIT_NOFILE: {Cur: 128, Max: 128}, syscall.RLIMIT_FSIZE: {Cur: 16 << 20, Max: 16 << 20}} {
		if err := syscall.Setrlimit(resource, &limit); err != nil {
			t.Fatal(err)
		}
	}
	media := filepath.Join(root, "media")
	if err := os.Mkdir(media, 0o700); err != nil {
		t.Fatal(err)
	}
	locator := filepath.Join(root, "source-link")
	if err := os.Symlink(media, locator); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(media, "movie.mp4")
	payload := make([]byte, 128*1024)
	if err := os.WriteFile(path, payload, 0o600); err != nil {
		t.Fatal(err)
	}
	discovered := make(chan scanTask, 1)
	if err := walkSource(context.Background(), storage.LibrarySource{ID: "source", Locator: locator}, discovered); err != nil {
		t.Fatal(err)
	}
	task := <-discovered
	if scenario != "regular" {
		// Rename keeps the original inode alive, preventing inode reuse from
		// accidentally making the replacement look like the discovered object.
		if err := os.Rename(path, path+".old"); err != nil {
			t.Fatal(err)
		}
		if scenario == "fifo" {
			if err := syscall.Mkfifo(path, 0o600); err != nil {
				t.Fatal(err)
			}
		} else {
			payload[0] = 1
			if err := os.WriteFile(path, payload, 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.Chtimes(path, task.info.ModTime(), task.info.ModTime()); err != nil {
				t.Fatal(err)
			}
		}
	}
	// Exercise the real worker and single-slot controller. A second acquisition
	// after the result proves an error did not retain the shared processing slot.
	control := processing.New(scannerOpenPolicy{})
	service := New(&lifecycleRepository{})
	service.workerCount = 1
	service.SetProcessingController(control)
	tasks := make(chan scanTask, 1)
	tasks <- task
	close(tasks)
	results := make(chan scanResult, 1)
	workContext, cancelWork := context.WithCancel(context.Background())
	defer cancelWork()
	// On the vulnerable implementation cancellation fires while open is stuck;
	// the parent still has to kill the child. No goroutine wraps the open itself.
	timer := time.AfterFunc(250*time.Millisecond, cancelWork)
	defer timer.Stop()
	fmt.Println("entering hash worker:", scenario)
	service.startHashWorkers(workContext, "scan", "library", tasks, results, false)
	result := <-results
	if scenario == "regular" {
		digest := sha256.Sum256(payload)
		if result.err != nil || result.file == nil || result.file.SHA256 != hex.EncodeToString(digest[:]) {
			t.Fatalf("symlinked source regular control: file=%+v err=%v", result.file, result.err)
		}
	} else if result.err == nil || result.file != nil {
		t.Fatalf("%s was hashed instead of rejected: file=%+v err=%v", scenario, result.file, result.err)
	}
	for range results {
		t.Fatal("unexpected extra worker result")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	release, err := control.Wait(ctx, processing.Hashing, nil)
	if err != nil {
		t.Fatalf("worker retained processing permit: %v", err)
	}
	release()
}

type scannerOpenPolicy struct{}

func (scannerOpenPolicy) GetProcessingPolicy(context.Context) (storage.ProcessingPolicy, error) {
	return storage.ProcessingPolicy{Mode: "low"}, nil
}
