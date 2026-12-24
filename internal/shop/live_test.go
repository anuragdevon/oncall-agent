package shop

import (
	"bufio"
	"context"
	"fmt"
	"net/http/httptest"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/anuragdevon/oncall-agent/internal/incident"
)

// TestBreakAndFix starts each curable incident, waits for its alert, applies the fix named in the
// ground truth and expects the alert condition to clear.
func TestBreakAndFix(t *testing.T) {
	if testing.Short() {
		t.Skip("starts real processes")
	}
	t.Parallel()
	for i := range scenarios {
		sc := &scenarios[i]
		if sc.fix.Kind == incident.FixNone {
			continue
		}
		t.Run(sc.id, func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithTimeout(t.Context(), 55*time.Second)
			defer cancel()
			dir := t.TempDir()
			st, err := Start(ctx, StartOptions{Incident: sc.id, DataDir: dir, Healthy: 3 * time.Second})
			if err != nil {
				t.Fatal(err)
			}
			defer st.Close()
			if _, err := st.WaitAlert(ctx); err != nil {
				t.Fatalf("no alert: %v", err)
			}
			if ok, why := st.Healthy(ctx); ok {
				t.Errorf("healthy as the alert fires: %s", why)
			}
			// Work through the HTTP API, as an agent in another process would.
			srv := httptest.NewServer(st.Handler())
			defer srv.Close()
			c := Dial(srv.URL)
			if c.Applied("run-1/fix") {
				t.Error("applied before it was asked for")
			}
			if err := c.Apply(ctx, "run-1/fix", sc.fix); err != nil {
				t.Fatal(err)
			}
			if !c.Applied("run-1/fix") {
				t.Error("not recorded as applied")
			}
			pid := st.proc(sc.fix.Service).cmd.Process.Pid
			if err := c.Apply(ctx, "run-1/fix", sc.fix); err != nil {
				t.Errorf("repeat: %v", err)
			}
			if again := st.proc(sc.fix.Service); sc.cause != "memory_leak" && again.cmd.Process.Pid != pid {
				t.Error("repeating a key ran the fix twice")
			}
			if err := c.Apply(ctx, "run-1/fix", incident.Fix{Kind: incident.FixNone}); err == nil {
				t.Error("a used key accepted a different fix")
			}
			if err := c.WaitHealthy(ctx); err != nil {
				t.Fatal(err)
			}
			st.Close()

			// The record belongs to the shop, so it is there when the shop comes back.
			again, err := Start(ctx, StartOptions{Incident: sc.id, DataDir: dir})
			if err != nil {
				t.Fatal(err)
			}
			defer again.Close()
			if !again.Applied("run-1/fix") || again.Applied("run-2/fix") {
				t.Error("applied keys did not survive a restart")
			}
		})
	}
}

const parentEnv = "ONCALL_SHOP_TEST_PARENT"

// runAsParent turns the test binary into a program that starts a stack, prints its process IDs and
// waits to be killed.
func runAsParent() {
	if os.Getenv(parentEnv) == "" {
		return
	}
	st, err := Start(context.Background(), StartOptions{Incident: "inc-05"})
	if err != nil {
		fmt.Println("error", err)
		os.Exit(1)
	}
	for _, p := range st.procs {
		fmt.Println(p.cmd.Process.Pid)
	}
	fmt.Println("dir", st.opt.DataDir)
	select {}
}

// TestNoOrphans kills the supervisor outright: every service must go with it.
func TestNoOrphans(t *testing.T) {
	if testing.Short() {
		t.Skip("starts real processes")
	}
	t.Parallel()
	cmd := exec.Command(os.Args[0])
	cmd.Env = append(os.Environ(), parentEnv+"=1")
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer cmd.Process.Kill()
	var pids []int
	sc := bufio.NewScanner(out)
	for sc.Scan() {
		if dir, ok := strings.CutPrefix(sc.Text(), "dir "); ok {
			defer os.RemoveAll(dir)
			break
		}
		pid, err := strconv.Atoi(sc.Text())
		if err != nil {
			t.Fatal(sc.Text())
		}
		pids = append(pids, pid)
	}
	if len(pids) != len(serviceNames) {
		t.Fatalf("got %d processes, want %d", len(pids), len(serviceNames))
	}
	cmd.Process.Signal(syscall.SIGKILL)
	cmd.Wait()
	deadline := time.Now().Add(5 * time.Second)
	for _, pid := range pids {
		for syscall.Kill(pid, 0) == nil {
			if time.Now().After(deadline) {
				syscall.Kill(pid, syscall.SIGKILL)
				t.Errorf("process %d outlived its supervisor", pid)
				break
			}
			time.Sleep(20 * time.Millisecond)
		}
	}
}
