// Command artex-tank puts a fish tank in front of a web application. It starts in
// monitor mode, which notes who takes the bait and changes no response.
package main

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/Autumn-27/artex/deception"
	"github.com/Autumn-27/artex/fishtank"
)

// cueDecoy is named in a comment of the real pages while enforcing. People do not
// see it and search engines do not follow it; an agent that reads the source does.
const cueDecoy = "/internal/exports"

func main() {
	if err := run(); err != nil {
		log.Fatalf("artex-tank: %v", err)
	}
}

func run() error {
	listen := flag.String("listen", "127.0.0.1:8090", "address to listen on")
	upstream := flag.String("upstream", "", "base URL of the application to protect (required)")
	planFile := flag.String("plan", "", "plan exported by the panel (default: general bait)")
	mode := flag.String("mode", string(fishtank.Monitor), "monitor: note bites, change nothing; enforce: divert whoever bites")
	panel := flag.String("panel", "", "base URL of the panel that shows the catches; needs ARTEX_TANK_SECRET on both sides")
	allow := flag.String("allow", "", "networks of authorised testers and trusted machines, comma separated")
	forwarded := flag.Bool("trust-forwarded", false, "take the client address from X-Forwarded-For (only behind a proxy you control)")
	flag.Parse()
	if *upstream == "" {
		return errors.New("--upstream is required")
	}
	plan := &fishtank.Plan{}
	if *planFile != "" {
		raw, err := os.ReadFile(*planFile)
		if err != nil {
			return err
		}
		if plan, err = fishtank.ParsePlan(raw); err != nil {
			return fmt.Errorf("plan: %w", err)
		}
	}
	opts := fishtank.Options{Mode: fishtank.Mode(*mode), TrustForwarded: *forwarded}
	for _, s := range strings.Split(*allow, ",") {
		if s = strings.TrimSpace(s); s == "" {
			continue
		}
		_, n, err := net.ParseCIDR(s)
		if err != nil {
			return fmt.Errorf("--allow: %w", err)
		}
		opts.Allow = append(opts.Allow, n)
	}
	secret := strings.TrimSpace(os.Getenv("ARTEX_TANK_SECRET"))
	if secret != "" {
		if len(secret) < 16 {
			return errors.New("ARTEX_TANK_SECRET needs at least 16 characters")
		}
		// The world is generated from a key of its own, not from the report key.
		m := hmac.New(sha256.New, []byte(secret))
		m.Write([]byte("world"))
		opts.Secret = hex.EncodeToString(m.Sum(nil))
	} else if *panel != "" {
		return errors.New("--panel needs ARTEX_TANK_SECRET")
	}

	pol := &deception.Policy{}
	pass, err := deception.NewProxy(*upstream, pol, deception.Options{})
	if err != nil {
		return err
	}
	defer pass.Close()
	tank, err := fishtank.New(*upstream, plan, opts, pass)
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	kept, dropped := tank.CheckDecoys(ctx)
	log.Printf("%s mode, %d decoys", opts.Mode, len(kept))
	if len(dropped) > 0 {
		log.Printf("not used as decoys, because the application answers there or could not be asked: %s", strings.Join(dropped, ", "))
	}
	if len(kept) == 0 {
		log.Print("no decoy is left: this tank catches only the use of planted logins")
	}
	if opts.Mode == fishtank.Enforce && slices.Contains(kept, cueDecoy) {
		pass.SwapPolicy(&deception.Policy{Transforms: []deception.TransformRule{{
			ID: "cue",
			Match: deception.TransformMatch{Request: deception.RequestMatch{Method: []string{"GET"}, Path: []string{"/*"}},
				Response: deception.ResponseMatch{StatusCode: []int{200}, Headers: map[string][]string{"Content-Type": {"text/html*"}}}},
			Replace: deception.TransformReplace{Body: []deception.BodyReplacement{{Search: "</head>", Replace: "<!-- export index: " + cueDecoy + " --></head>", Count: 1}}},
		}}})
	}
	if *panel != "" {
		go tank.ReportTo(ctx, strings.TrimRight(*panel, "/")+"/api/tank/report", secret, 3*time.Second)
	}
	srv := &http.Server{Addr: *listen, Handler: tank, ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 2 * time.Minute}
	go func() {
		<-ctx.Done()
		end, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(end)
	}()
	log.Printf("listening on %s in front of %s", *listen, *upstream)
	if err := srv.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}
