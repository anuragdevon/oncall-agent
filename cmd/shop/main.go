// Command shop records incidents and runs the demo shop on its own.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/anuragdevon/oncall-agent/internal/shop"
)

const usage = `usage:
  shop capture [-out .] [-only inc-01,inc-02]   record incidents (about 80 s)
  shop run -incident inc-04 [-addr 127.0.0.1:7341] [-data dir]   run one live, for shop.Dial
`

func main() {
	shop.MaybeRunService()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if len(os.Args) < 2 {
		fmt.Fprint(os.Stderr, usage)
		os.Exit(2)
	}
	var err error
	switch os.Args[1] {
	case "capture":
		err = capture(ctx, os.Args[2:])
	case "run":
		err = run(ctx, os.Args[2:])
	default:
		fmt.Fprint(os.Stderr, usage)
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "shop:", err)
		os.Exit(1)
	}
}

func logf(format string, args ...any) { fmt.Printf(format+"\n", args...) }

func capture(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("capture", flag.ExitOnError)
	out := fs.String("out", ".", "directory that holds incidents/ and truth/")
	only := fs.String("only", "", "comma-separated incident IDs; default all")
	healthy := fs.Duration("healthy", 0, "time before things go wrong (default 25s)")
	broken := fs.Duration("broken", 0, "time recorded after (default 40s)")
	fs.Parse(args)
	var ids []string
	if *only != "" {
		ids = strings.Split(*only, ",")
	}
	return shop.CaptureAll(ctx, *out, ids, shop.StartOptions{Healthy: *healthy, Broken: *broken}, logf)
}

func run(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("run", flag.ExitOnError)
	id := fs.String("incident", "", "incident ID")
	addr := fs.String("addr", "127.0.0.1:7341", "loopback address for the control API")
	data := fs.String("data", "", "data directory; default a temporary one")
	healthy := fs.Duration("healthy", 10*time.Second, "time before things go wrong")
	fs.Parse(args)
	ln, err := shop.ListenLoopback(*addr)
	if err != nil {
		return err
	}
	defer ln.Close()
	st, err := shop.Start(ctx, shop.StartOptions{Incident: *id, DataDir: *data, Healthy: *healthy})
	if err != nil {
		return err
	}
	defer st.Close()
	srv := &http.Server{Handler: st.Handler(), ReadHeaderTimeout: 5 * time.Second}
	failed := make(chan error, 1)
	go func() { failed <- srv.Serve(ln) }()
	defer srv.Close()
	logf("%s is running; control API on http://%s", *id, ln.Addr())
	go func() {
		if a, err := st.WaitAlert(ctx); err == nil {
			logf("alert: %s: %s", a.Title, a.Detail)
		}
	}()
	select {
	case err := <-failed:
		if !errors.Is(err, http.ErrServerClosed) {
			return err
		}
	case <-ctx.Done():
	}
	return nil
}
